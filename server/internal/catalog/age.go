package catalog

import (
	"regexp"
	"strconv"
	"strings"
)

// Unrated is ContentAge's answer for no rating, or one it doesn't know.
const Unrated = -1

// ContentAge is the youngest age a rating is meant for, or Unrated. It
// reads the US film (G, PG, PG-13, R, NC-17) and television (TV-Y to TV-MA)
// ratings, a number on its own ("12", "16+"), and the forms Jellyfin and
// Emby write with a country in front ("DE-12", "FSK-16", "GB-15",
// "GB-12A", "AU-M", "CA-14A"). A television rating with content descriptors
// ("TV-MA-L", "TV-14-DLSV") is its base rating. Anything else, including "NR", "Not Rated"
// and "Unrated", is Unrated: a rating the server can't read is never
// taken to be a mild one.
//
// The ages of the letter ratings are the usual guidance for each, rounded
// to what the kids profile offers (all ages, 7, 10, 13, 16): PG is 10, R 17,
// TV-14 14, TV-MA 17.
func ContentAge(rating string) int {
	s := strings.ToUpper(strings.TrimSpace(rating))
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return Unrated
	}
	s = tvDescriptors.ReplaceAllString(s, "$1$2")
	// What the whole string is, first: "NC-17" and "TV-14" begin like a
	// country code.
	if age, ok := ageNames[s]; ok {
		return age
	}
	country := ""
	// At most two prefixes ("US-TV-14", "DE-FSK-12").
	for range 2 {
		m := ratingCountry.FindStringSubmatch(s)
		// "TV" is the television rating system, not a country: what
		// follows an unknown "TV-" rating is no rating of its own.
		if m == nil || m[1] == "TV" {
			break
		}
		if country == "" || m[1] != "FSK" {
			country = m[1]
		}
		s = tvDescriptors.ReplaceAllString(m[2], "$1$2")
		if age, ok := ageNames[country+":"+s]; ok {
			return age
		}
		if age, ok := ageNames[s]; ok {
			return age
		}
	}
	if m := ageNumber.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n <= 21 {
			return n
		}
	}
	return Unrated
}

// tvDescriptors are the content descriptors written after a US television
// rating ("TV-MA-L", "TV-14-DLSV", "TV-PG L"): the rating is the base.
var tvDescriptors = regexp.MustCompile(`(^|[-: ])(TV-(?:Y7|Y|G|PG|14|MA))(?:[- ][A-Z]{1,5})+$`)

// ratingCountry is a country (or FSK) written before a rating: "DE-12",
// "GB 15", "US:TV-14".
var ratingCountry = regexp.MustCompile(`^([A-Z]{2,4})[-: ] ?(.+)$`)

// ageNumber is a rating that is an age: "12", "16+", "14A", "R18+",
// "MA15+".
var ageNumber = regexp.MustCompile(`^(?:MA|R|M)?-?(\d{1,2})\+?[A-Z]?\+?$`)

// ageNames are the ratings that are names. "CC:NAME" is NAME in country CC
// only.
var ageNames = map[string]int{
	// US film.
	"G": 0, "PG": 10, "PG-13": 13, "R": 17, "NC-17": 18,
	// US television.
	"TV-Y": 0, "TV-Y7": 7, "TV-Y7-FV": 7, "TV-G": 0, "TV-PG": 10, "TV-14": 14, "TV-MA": 17,
	// Without a minimum age, in several countries: GB "U", Netherlands
	// "AL", Sweden "BTL", Brazil "L", "ALL".
	"U": 0, "AL": 0, "ALL": 0, "BTL": 0, "L": 0, "UC": 0,
	"AU:M": 15, "NZ:M": 16, "M": 15,
	"GB:R18": 18, "R18": 18,
	"X": 18,
	// Not rated.
	"NR": Unrated, "NOT RATED": Unrated, "UNRATED": Unrated, "NOT-RATED": Unrated, "UR": Unrated,
	"N/A": Unrated, "NA": Unrated, "NONE": Unrated,
}
