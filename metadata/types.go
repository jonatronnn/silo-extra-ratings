// Package metadata holds the plugin's own request and result types. It has no
// protobuf dependency: main.go translates between these types and the wire
// format, and provider/ and trakt/ work only in these terms.
package metadata

// MetadataRequest is one enrichment lookup. ProviderIDs carries the external
// IDs a higher-priority provider already resolved; this plugin never searches,
// so without an imdb, tmdb or tvdb entry there is nothing to look up.
type MetadataRequest struct {
	ProviderIDs map[string]string
	ContentType string // "movie" or "series"
}

// Rating source keys this plugin reports. They are the same keys Silo's own
// NFO reader uses (internal/metadata/nfo/ratings.go), so a title rated by an
// NFO file and by this plugin shows one row per source, and the plain-text
// marks ("Metacritic", "Letterboxd", "Trakt") match what the Silo Rating Icons
// userscript looks for.
//
// Silo keeps a key only if the capability declares it under rating_sources in
// manifest.json; TestManifestDeclaresEverySource checks both agree.
const (
	RatingSourceMetacritic = "metacritic"
	RatingSourceLetterboxd = "letterboxd"
	RatingSourceTrakt      = "trakt"
)

// AllRatingSources lists every key the plugin can report, sorted.
var AllRatingSources = []string{RatingSourceLetterboxd, RatingSourceMetacritic, RatingSourceTrakt}

// RatingSource is one source's rating on Silo's common 0-100 scale, plus how
// many votes produced it (0 when unknown).
type RatingSource struct {
	Score float64
	Votes int64
}

// MetadataResult is what one lookup contributes: per-source ratings only. The
// plugin is a pure add-on, so it never sends titles, dates, genres, the four
// built-in rating columns or identity, and it can sit beside the official
// MDBList plugin without the two fighting over fields.
type MetadataResult struct {
	RatingSources map[string]RatingSource
}
