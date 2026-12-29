package assistant

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"
)

// fixtureItem is a title in the fixture library.
type fixtureItem struct {
	libItem
	overview string
	// seasons of a series: each season's episodes.
	seasons [][]fixtureItem
	// lines spoken in a film or episode, at their start in ms.
	lines map[int64]string
}

func film(ref, title string, year int, genres []string, overview string) fixtureItem {
	return fixtureItem{libItem: libItem{Ref: ref, Kind: "movie", Title: title, Year: year, Genres: genres}, overview: overview}
}

func episode(title, overview string) fixtureItem {
	return fixtureItem{libItem: libItem{Kind: "episode", Title: title}, overview: overview}
}

// fixtureLibrary is a small library behind the routes the tools read, for
// the tests and the eval: films, series with episodes and overviews, and
// a few lines of dialog.
type fixtureLibrary struct {
	items []fixtureItem
	byRef map[string]*fixtureItem
	// calls counts requests.
	calls atomic.Int64
}

func newFixtureLibrary() *fixtureLibrary {
	l := &fixtureLibrary{items: []fixtureItem{
		film("m-walle", "WALL-E", 2008, []string{"Animation", "Science Fiction", "Family"},
			"In a distant future, a small waste-collecting robot left alone on an abandoned Earth falls in love and follows a probe into space."),
		film("m-nemo", "Finding Nemo", 2003, []string{"Animation", "Family"},
			"A timid clownfish crosses the ocean to find his son, taken by a diver to a dentist's aquarium."),
		film("m-jaws", "Jaws", 1975, []string{"Thriller", "Horror"},
			"A great white shark terrorizes a beach town on the Fourth of July weekend; a police chief, a scientist and a fisherman hunt it."),
		film("m-martian", "The Martian", 2015, []string{"Science Fiction", "Drama"},
			"An astronaut stranded on Mars after a storm grows potatoes and improvises to survive until a rescue can reach him."),
		film("m-toystory", "Toy Story", 1995, []string{"Animation", "Family", "Comedy"},
			"A cowboy doll feels threatened when a flashy space ranger action figure becomes his child's new favorite toy."),
		film("m-up", "Up", 2009, []string{"Animation", "Family", "Adventure"},
			"A widowed balloon seller ties thousands of balloons to his house and floats to South America, with a stowaway scout."),
		film("m-inception", "Inception", 2010, []string{"Science Fiction", "Action"},
			"A thief who steals secrets from dreams is hired to plant an idea in a mind instead, layers of dreams deep."),
		film("m-matrix", "The Matrix", 1999, []string{"Science Fiction", "Action"},
			"A hacker learns the world is a simulation run by machines and joins a rebellion against them."),
		film("m-jurassic", "Jurassic Park", 1993, []string{"Adventure", "Science Fiction"},
			"Cloned dinosaurs escape on an island theme park during a storm, trapping visitors and scientists."),
		film("m-titanic", "Titanic", 1997, []string{"Romance", "Drama"},
			"Two young people from different classes fall in love aboard the doomed ocean liner on its maiden voyage."),
		film("m-bttf", "Back to the Future", 1985, []string{"Science Fiction", "Comedy"},
			"A teenager is sent thirty years into the past in a time-traveling car and must make sure his parents meet."),
		film("m-groundhog", "Groundhog Day", 1993, []string{"Comedy", "Romance", "Fantasy"},
			"A cynical TV weatherman covering a small-town festival relives the same day again and again."),
		film("m-ratatouille", "Ratatouille", 2007, []string{"Animation", "Family", "Comedy"},
			"A rat who dreams of being a chef teams up with a kitchen boy in a Paris restaurant."),
		film("m-interstellar", "Interstellar", 2014, []string{"Science Fiction", "Drama"},
			"Astronauts travel through a wormhole near Saturn to find a new home as crops fail on Earth."),
		film("m-alien", "Alien", 1979, []string{"Horror", "Science Fiction"},
			"The crew of a commercial spaceship is hunted by a deadly creature after answering a distress call."),
		film("m-gravity", "Gravity", 2013, []string{"Science Fiction", "Thriller"},
			"Two astronauts are left adrift in orbit after debris destroys their shuttle."),
		film("m-frozen", "Frozen", 2013, []string{"Animation", "Family", "Musical"},
			"A princess sets off with an ice harvester, his reindeer and a snowman to find her sister, whose powers trapped the kingdom in winter."),
		film("m-spirited", "Spirited Away", 2001, []string{"Animation", "Fantasy"},
			"A girl wanders into a world of spirits and works in a bathhouse to free her parents, who were turned into pigs."),
		film("m-moon", "Moon", 2009, []string{"Science Fiction", "Drama"},
			"A lone worker nearing the end of a three-year stint mining helium on the far side of the Moon meets someone who looks exactly like him."),
		film("m-robots", "Robots", 2005, []string{"Animation", "Family", "Comedy"},
			"A young inventor robot travels to the big city to meet his idol and finds a company scrapping old robots."),
		{libItem: libItem{Ref: "s-harbor", Kind: "series", Title: "Harbor Lights", Year: 2019, Genres: []string{"Comedy"}},
			overview: "A sitcom about the staff of a struggling seaside hotel.",
			seasons: [][]fixtureItem{
				{
					episode("Grand Opening", "The hotel reopens under new management and the first guests are a wedding party."),
					episode("The Beach Day", "The staff close the hotel for a day at the beach, where a sandcastle contest gets out of hand."),
					episode("Room 12", "A guest refuses to leave his room and the staff suspect he is hiding something."),
				},
				{
					episode("Storm Season", "A storm cuts the power and the guests tell ghost stories in the lobby."),
					episode("The Food Critic", "A famous food critic checks in and the kitchen panics over the soup."),
					episode("Lost Dog", "A guest's dog goes missing and the whole staff searches the town."),
				},
			}},
		{libItem: libItem{Ref: "s-planet", Kind: "series", Title: "Planet Earth", Year: 2006, Genres: []string{"Documentary"}},
			overview: "A nature documentary series about the planet's habitats.",
			seasons: [][]fixtureItem{{
				episode("From Pole to Pole", "A journey across the planet following the sun's seasonal path."),
				episode("Mountains", "Snow leopards, ibex and golden eagles in the world's highest places."),
				episode("Caves", "Blind fish, bats and swiftlets in the darkness under the ground."),
				episode("Deserts", "Camels, sandgrouse and sandstorms in the driest places."),
				episode("Shallow Seas", "Humpback whales, coral reefs and sharks hunting near the coast."),
				episode("Jungles", "Birds of paradise dance and chimpanzees hunt in the rainforest."),
			}}},
		{libItem: libItem{Ref: "s-starcadets", Kind: "series", Title: "Star Cadets", Year: 2021, Genres: []string{"Animation", "Kids"}},
			overview: "Young cadets learn to fly a spaceship.",
			seasons: [][]fixtureItem{{
				episode("First Flight", "The cadets take the training ship out for the first time and get lost behind the Moon."),
				episode("The Comet Picnic", "A picnic on a passing comet goes wrong when it starts to melt."),
				episode("Robot Friend", "The cadets fix a broken robot they find floating near a space station."),
			}}},
	}}
	l.byRef = map[string]*fixtureItem{}
	for i := range l.items {
		it := &l.items[i]
		l.byRef[it.Ref] = it
		for s := range it.seasons {
			for e := range it.seasons[s] {
				ep := &it.seasons[s][e]
				ep.Ref = it.Ref + "/s" + strconv.Itoa(s+1) + "e" + strconv.Itoa(e+1)
				ep.Series, ep.SeriesTitle, ep.Season, ep.Number = it.Ref, it.Title, float64(s+1), float64(e+1)
				l.byRef[ep.Ref] = ep
			}
		}
	}
	l.byRef["m-groundhog"].lines = map[int64]string{1834000: "What if there is no tomorrow? There wasn't one today."}
	l.byRef["m-jaws"].lines = map[int64]string{4210000: "You're gonna need a bigger boat."}
	l.byRef["s-harbor/s2e2"].lines = map[int64]string{612000: "Nobody touches the soup until the critic has left."}
	return l
}

// words are s's letters and digits runs, lower case.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// matches: every word of q starts a word of title (as the catalog's
// search does, roughly).
func matches(title, q string) bool {
	tw := words(title)
	qw := words(q)
	if len(qw) == 0 {
		return false
	}
	for _, w := range qw {
		found := false
		for _, t := range tw {
			if strings.HasPrefix(t, w) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	writeJSON(w, map[string]any{"error": map[string]any{"code": "not_found", "message": "not found"}})
}

func (l *fixtureLibrary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.calls.Add(1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		q, kinds := r.URL.Query().Get("q"), r.URL.Query().Get("kinds")
		out := []libItem{}
		for _, it := range l.items {
			if (kinds == "" || strings.Contains(kinds, it.Kind)) && matches(it.Title, q) {
				out = append(out, it.libItem)
			}
		}
		writeJSON(w, map[string]any{"items": out})
	})
	list := func(kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			genre, decade := r.URL.Query().Get("genre"), r.URL.Query().Get("decade")
			out := []libItem{}
			for _, it := range l.items {
				if it.Kind != kind || (genre != "" && !hasGenre(it.Genres, genre)) {
					continue
				}
				if d, err := strconv.Atoi(decade); err == nil && (it.Year < d || it.Year > d+9) {
					continue
				}
				out = append(out, it.libItem)
			}
			writeJSON(w, map[string]any{"items": out})
		}
	}
	mux.HandleFunc("GET /api/v1/movies", list("movie"))
	mux.HandleFunc("GET /api/v1/series", list("series"))
	mux.HandleFunc("GET /api/v1/series/{ref}/seasons", func(w http.ResponseWriter, r *http.Request) {
		it := l.byRef[r.PathValue("ref")]
		if it == nil || it.Kind != "series" {
			notFound(w)
			return
		}
		out := []libItem{}
		for s := range it.seasons {
			out = append(out, libItem{Ref: it.Ref + "/s" + strconv.Itoa(s+1), Kind: "season", Title: "Season " + strconv.Itoa(s+1), Number: float64(s + 1)})
		}
		writeJSON(w, map[string]any{"items": out})
	})
	mux.HandleFunc("GET /api/v1/series/{ref}/seasons/{season}/episodes", func(w http.ResponseWriter, r *http.Request) {
		it := l.byRef[r.PathValue("ref")]
		sn := strings.TrimPrefix(r.PathValue("season"), r.PathValue("ref")+"/s")
		n, err := strconv.Atoi(sn)
		if it == nil || err != nil || n < 1 || n > len(it.seasons) {
			notFound(w)
			return
		}
		out := []libItem{}
		for _, e := range it.seasons[n-1] {
			// Episode lists give no series or season of their own here.
			out = append(out, libItem{Ref: e.Ref, Kind: "episode", Title: e.Title, Number: e.Number})
		}
		writeJSON(w, map[string]any{"items": out})
	})
	mux.HandleFunc("GET /api/v1/items/{ref}", func(w http.ResponseWriter, r *http.Request) {
		it := l.byRef[r.PathValue("ref")]
		if it == nil {
			notFound(w)
			return
		}
		writeJSON(w, map[string]any{"ref": it.Ref, "kind": it.Kind, "title": it.Title, "year": it.Year, "genres": it.Genres,
			"series": it.Series, "series_title": it.SeriesTitle, "season": it.Season, "number": it.Number,
			"overview": it.overview, "season_count": len(it.seasons)})
	})
	mux.HandleFunc("GET /api/v1/search/dialogue", func(w http.ResponseWriter, r *http.Request) {
		q := words(r.URL.Query().Get("q"))
		hits := []any{}
		for _, it := range l.byRef {
			for at, line := range it.lines {
				lw := strings.Join(words(line), " ")
				all := true
				for _, w := range q {
					if !strings.Contains(" "+lw+" ", " "+w+" ") {
						all = false
					}
				}
				if all {
					hits = append(hits, map[string]any{"item": it.libItem, "start_ms": at, "end_ms": at + 2000, "line": line, "phrase": true})
				}
			}
		}
		writeJSON(w, map[string]any{"hits": hits})
	})
	mux.ServeHTTP(w, r)
}
