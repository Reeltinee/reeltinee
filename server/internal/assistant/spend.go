package assistant

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/reeltinee/reeltinee/internal/store"
)

// Prices are a model's prices in billionths of a US dollar per token
// (nano-USD): $0.10 per million tokens is 100.
type Prices struct {
	Input, Output, CacheWrite, CacheRead int64
}

// longPrompt is the prompt size, in input tokens (cached ones included),
// above which Claude Haiku 5.5 bills at its long-prompt prices.
const longPrompt = 100_000

var (
	// haikuPrices are Claude Haiku 5.5's, for prompts up to longPrompt:
	// $0.10 input, $0.50 output per million tokens; a five-minute cache
	// write is 1.25 times input, a cache read 0.1 times.
	haikuPrices = Prices{Input: 100, Output: 500, CacheWrite: 125, CacheRead: 10}
	// haikuLongPrices are its prices for longer prompts ($0.50 / $2.50).
	haikuLongPrices = Prices{Input: 500, Output: 2500, CacheWrite: 625, CacheRead: 50}
	// sonnetPrices are Claude Sonnet 5.5's ($2 / $10; cache reads $0.10),
	// for the eval's comparison only (eval_test.go).
	sonnetPrices = Prices{Input: 2000, Output: 10000, CacheWrite: 2500, CacheRead: 100}
)

// pricesFor is model's prices for a prompt of promptTokens; ok is false
// for a model the server doesn't know the prices of.
func pricesFor(model string, promptTokens int64) (Prices, bool) {
	switch model {
	case Model:
		if promptTokens > longPrompt {
			return haikuLongPrices, true
		}
		return haikuPrices, true
	case evalSonnet:
		return sonnetPrices, true
	}
	return Prices{}, false
}

// cost is what a response's usage cost, in nano-USD.
func cost(model string, u anthropic.Usage) int64 {
	prompt := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	p, _ := pricesFor(model, prompt)
	return u.InputTokens*p.Input + u.OutputTokens*p.Output +
		u.CacheCreationInputTokens*p.CacheWrite + u.CacheReadInputTokens*p.CacheRead
}

// worstCase is the most a call can cost: its prompt, estimated from its
// size at two bytes a token (real text runs nearer four), all billed as
// cache writes, the dearest input, and maxTokens of output.
func worstCase(model string, promptBytes int, maxTokens int64) int64 {
	tokens := int64(promptBytes/2 + 1)
	p, ok := pricesFor(model, tokens)
	if !ok {
		// Unknown prices: never let it run.
		return 1 << 62
	}
	return tokens*p.CacheWrite + maxTokens*p.Output
}

// staleHold is how long a month's holds may go without a change before
// they are taken for a crashed server's and dropped: far longer than a
// request's deadline.
const staleHold = 2 * time.Minute

// spend keeps the month's spending in the database (assistant_spend).
type spend struct {
	st *store.Store
	// capNano is the monthly cap.
	capNano int64
}

// month is t's UTC calendar month, the table's key.
func month(t time.Time) string { return t.UTC().Format("2006-01") }

// hold sets aside amount for a call about to be made, if the month's
// spending, what calls under way have set aside, and amount stay within
// the cap; ok is false when they wouldn't (the assistant rests). The
// conditional update is atomic on both backends, so members asking at
// once can't together pass the cap.
func (s *spend) hold(ctx context.Context, now time.Time, amount int64) (ok bool, err error) {
	m, ts := month(now), now.Unix()
	err = s.st.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO assistant_spend (month, updated_at) VALUES (?, ?) ON CONFLICT (month) DO NOTHING`, m, ts); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE assistant_spend SET held_nano = 0 WHERE month = ? AND held_nano > 0 AND updated_at < ?`,
			m, now.Add(-staleHold).Unix()); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE assistant_spend SET held_nano = held_nano + ?, updated_at = ?
			WHERE month = ? AND spent_nano + held_nano + ? <= ?`, amount, ts, m, amount, s.capNano)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		ok = n == 1
		return err
	})
	return ok, err
}

// settle gives back held, set aside in held's month m, and adds what the
// call cost and its tokens.
func (s *spend) settle(ctx context.Context, now time.Time, m string, held, spent int64, u anthropic.Usage, called bool) error {
	calls := 0
	if called {
		calls = 1
	}
	_, err := s.st.W.ExecContext(ctx, `UPDATE assistant_spend SET
		held_nano = CASE WHEN held_nano > ? THEN held_nano - ? ELSE 0 END,
		spent_nano = spent_nano + ?, calls = calls + ?,
		input_tokens = input_tokens + ?, output_tokens = output_tokens + ?,
		cache_read_tokens = cache_read_tokens + ?, cache_write_tokens = cache_write_tokens + ?,
		updated_at = ?
		WHERE month = ?`, held, held, spent, calls, u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens,
		now.Unix(), m)
	return err
}

// Status is the assistant's month so far, for the admin's Server page.
type Status struct {
	// On is whether the assistant is configured.
	On bool `json:"on"`
	// Month is the UTC calendar month ("2026-12").
	Month string `json:"month"`
	// SpentUSD is what it has spent this month and CapUSD the most it may.
	SpentUSD float64 `json:"spent_usd"`
	CapUSD   float64 `json:"cap_usd"`
	// Calls is how many model calls it made this month; Resting is true
	// once the month's spending has reached the cap.
	Calls   int64 `json:"calls"`
	Resting bool  `json:"resting"`
}

func (s *spend) status(ctx context.Context, now time.Time) (Status, error) {
	out := Status{Month: month(now), CapUSD: float64(s.capNano) / 1e9}
	var spent int64
	err := s.st.R.QueryRowContext(ctx, `SELECT spent_nano, calls FROM assistant_spend WHERE month = ?`, out.Month).Scan(&spent, &out.Calls)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.SpentUSD = float64(spent) / 1e9
	out.Resting = spent >= s.capNano
	return out, nil
}
