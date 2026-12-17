package provider

import (
	"context"
	"math"
	"strconv"
	"strings"

	"silo-plugin-extra-ratings/metadata"
)

// GetMetadata enriches an item another provider already identified.
//
// It returns (nil, nil) when the request carries no imdb or tmdb ID, when the
// item type is one MDBList does not cover, and when MDBList has nothing to
// say. It returns an error, wrapping one of the sentinels in errors.go, when
// MDBList could not answer: no key, a rejected key, a spent quota, an outage,
// or an unusable answer; and when the caller's context ends.
func (c *Client) GetMetadata(ctx context.Context, req metadata.MetadataRequest) (*metadata.MetadataResult, error) {
	mediaType, ok := mdblistMediaType(req.ContentType)
	if !ok {
		return nil, nil
	}

	idProvider, mediaID, ok := lookupID(req.ProviderIDs)
	if !ok {
		// Nothing upstream resolved. This plugin never searches, so there is
		// no fallback path from here.
		return nil, nil
	}

	response, err := c.FetchMedia(ctx, idProvider, mediaType, mediaID)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, nil
	}

	return resultFromResponse(response, mediaType), nil
}

// lookupID picks the ID to query MDBList with. TMDB comes first because
// MDBList's batch endpoint types its IDs as integers: a TMDB ID matches that
// contract, while sending IMDb's tt-prefixed strings relies on behavior the
// schema does not promise. Both routes answer the single-title lookup alike.
func lookupID(providerIDs map[string]string) (idProvider, mediaID string, ok bool) {
	if tmdbID := normalizeTMDbID(providerIDs["tmdb"]); tmdbID != "" {
		return "tmdb", tmdbID, true
	}
	if imdbID := normalizeIMDbID(providerIDs["imdb"]); imdbID != "" {
		return "imdb", imdbID, true
	}
	return "", "", false
}

func normalizeIMDbID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	digits, ok := strings.CutPrefix(value, "tt")
	if !ok || digits == "" {
		return ""
	}
	if _, err := strconv.ParseUint(digits, 10, 64); err != nil {
		return ""
	}
	return value
}

// normalizeTMDbID returns a TMDB ID in canonical decimal form, so "0578" and
// "578" are one lookup and a batch answer's ids.tmdb matches the request.
func normalizeTMDbID(value string) string {
	id, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil || id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

// mdblistMediaType maps Silo's item type onto MDBList's path segment. Seasons
// and episodes are absent on purpose: MDBList works at title level only, and
// the manifest's default_priority omits them so the host does not ask.
func mdblistMediaType(itemType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(itemType)) {
	case "movie":
		return "movie", true
	case "series", "show", "tv":
		return "show", true
	default:
		return "", false
	}
}

// resultFromResponse keeps the Metacritic, Letterboxd and Trakt ratings from
// one MDBList body and nothing else.
//
// mediaType is the route the lookup used ("movie" or "show"). A body that
// answers with the other type means the external ID resolved to a different
// kind of title, so nothing from it is safe to attach.
func resultFromResponse(response *mediaResponse, mediaType string) *metadata.MetadataResult {
	if responseType := strings.ToLower(strings.TrimSpace(response.Type)); responseType != "" && responseType != mediaType {
		return nil
	}
	sources := ratingSources(response)
	if len(sources) == 0 {
		return nil
	}
	return &metadata.MetadataResult{RatingSources: sources}
}

// ratingSourceNames maps the MDBList sources this plugin reports onto Silo's
// keys. "metacriticuser" (Metacritic's user score) is deliberately not mapped:
// the Metacritic mark shows the critics' Metascore.
var ratingSourceNames = map[string]string{
	"metacritic": metadata.RatingSourceMetacritic,
	"letterboxd": metadata.RatingSourceLetterboxd,
	"trakt":      metadata.RatingSourceTrakt,
}

// valueScales converts a source's own-scale "value" to 0-100 when MDBList sent
// no "score". The Jaws fixture pins them: metacritic value 87 = score 87,
// trakt value 78 = score 78, letterboxd value 8 = score 80 (MDBList doubles
// Letterboxd's five stars to ten).
var valueScales = map[string]float64{
	metadata.RatingSourceMetacritic: 1,
	metadata.RatingSourceTrakt:      1,
	metadata.RatingSourceLetterboxd: 10,
}

// ratingSources reports the sources in ratingSourceNames on the common 0-100
// scale. "score" is MDBList's own 0-100 normalisation and leads; "value" is
// the fallback. Any other source, and an unrated one, is skipped.
func ratingSources(response *mediaResponse) map[string]metadata.RatingSource {
	sources := make(map[string]metadata.RatingSource)
	for _, entry := range response.Ratings {
		name, ok := ratingSourceNames[strings.ToLower(strings.TrimSpace(entry.Source))]
		if !ok {
			continue
		}

		score, hasScore := positive(entry.Score)
		if !hasScore {
			value, hasValue := positive(entry.Value)
			if !hasValue {
				continue
			}
			score = value * valueScales[name]
		}
		if score > 100 {
			// Past the top of the scale means the scale guess is wrong for
			// this title; storing it would be worse than storing nothing.
			continue
		}

		var votes int64
		if count, ok := positive(entry.Votes); ok {
			votes = int64(count)
		}
		sources[name] = metadata.RatingSource{Score: math.Round(score*10) / 10, Votes: votes}
	}
	if len(sources) == 0 {
		return nil
	}
	return sources
}

// positive reports a rating figure MDBList actually supplied.
//
// Zero doubles as the absent sentinel, so a genuine 0% Tomatometer is dropped
// rather than stored. That is a host limitation, not a choice made here: the
// host's own merge skips a zero source value and only writes the column when
// the value is above zero, so emitting a bare 0 would be discarded anyway.
// Distinguishing the two needs nullable rating fields host side.
func positive(value *float64) (float64, bool) {
	if value == nil || *value <= 0 {
		return 0, false
	}
	return *value, true
}
