package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"os"
	"reflect"
	"testing"

	"silo-plugin-extra-ratings/metadata"
)

// jawsFixturePath is a real captured MDBList response (from the official
// Silo MDBList plugin). The scales below are pinned to it.
const jawsFixturePath = "testdata/movie_jaws.json"

func jawsFixture(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(jawsFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", jawsFixturePath, err)
	}
	return string(data)
}

func decodeResponse(t *testing.T, body string) *mediaResponse {
	t.Helper()
	var decoded mediaResponse
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("decode media response: %v", err)
	}
	return &decoded
}

func TestExtraSourcesPinnedToJawsFixture(t *testing.T) {
	result := resultFromResponse(decodeResponse(t, jawsFixture(t)), "movie")
	if result == nil {
		t.Fatal("no result for Jaws")
	}
	want := map[string]metadata.RatingSource{
		metadata.RatingSourceMetacritic: {Score: 87, Votes: 21},
		metadata.RatingSourceTrakt:      {Score: 78, Votes: 14033},
		metadata.RatingSourceLetterboxd: {Score: 80, Votes: 876082},
	}
	if !reflect.DeepEqual(result.RatingSources, want) {
		t.Fatalf("rating sources = %#v, want %#v", result.RatingSources, want)
	}
}

func TestValueFallbackAndSkips(t *testing.T) {
	body := `{"type":"movie","ratings":[
		{"source":"letterboxd","value":7.6,"score":null,"votes":10},
		{"source":"metacritic","value":null,"score":null},
		{"source":"metacriticuser","value":8,"score":80},
		{"source":"imdb","value":8.1,"score":81},
		{"source":"trakt","value":null,"score":140}]}`
	result := resultFromResponse(decodeResponse(t, body), "movie")
	want := map[string]metadata.RatingSource{
		metadata.RatingSourceLetterboxd: {Score: 76, Votes: 10},
	}
	if result == nil || !reflect.DeepEqual(result.RatingSources, want) {
		t.Fatalf("got %#v, want %#v", result, want)
	}
}

func TestWrongTypeIsDropped(t *testing.T) {
	if got := resultFromResponse(decodeResponse(t, jawsFixture(t)), "show"); got != nil {
		t.Fatalf("a movie body answered a show lookup: %#v", got)
	}
}

func TestNothingToReport(t *testing.T) {
	body := `{"type":"show","ratings":[{"source":"imdb","value":8,"score":80}]}`
	if got := resultFromResponse(decodeResponse(t, body), "show"); got != nil {
		t.Fatalf("expected nil, got %#v", got)
	}
}

func ratingsBody(ratings string) string {
	return `{"title":"Test","type":"movie","ratings":` + ratings + `}`
}

// fakeAPI is a stand-in MDBList. It records every request so tests can assert
// both the route the plugin chose and, just as importantly, that it made no
// request at all when it had nothing to look up.
type fakeAPI struct {
	server *httptest.Server

	mu     sync.Mutex
	paths  []string
	keys   []string
	status int
	body   string
}

func newFakeAPI(t *testing.T, status int, body string) *fakeAPI {
	t.Helper()

	api := &fakeAPI{status: status, body: body}
	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		api.paths = append(api.paths, r.URL.Path)
		api.keys = append(api.keys, r.URL.Query().Get("apikey"))
		status, body := api.status, api.body
		api.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(api.server.Close)
	return api
}

func (a *fakeAPI) requests() (paths, keys []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.paths...), append([]string(nil), a.keys...)
}

func (a *fakeAPI) client(apiKey string) *Client {
	client := NewClient()
	client.SetBaseURL(a.server.URL)
	client.SetAPIKey(apiKey)
	return client
}

// TestRatingsPinnedToJawsFixture is the most important test in the repo: it
// fixes the per-source scale conversion against a real response.
//
// Pinned from testdata/movie_jaws.json:
//
//	imdb      value 8.1  score 81  -> rating_imdb        8.1  (Silo scale 0-10)
//	tmdb      value 76   score 76  -> rating_tmdb        7.6  (Silo scale 0-10)
//	tomatoes  value 97   score 97  -> rating_rt_critic   97   (Silo scale 0-100)
//	audience  not present          -> rating_rt_audience unset
//
// IMDb publishes out of 10 so its "value" passes straight through, while
// TMDB's "value" is already a percentage and has to be divided by ten. The
// fixture also carries metacritic 87, trakt 78, letterboxd 8/80 and
// rogerebert 4, which Silo has no column for; asserting each of the four
// fields exactly is therefore also the check that none of those leaked into a
// column that is not theirs.
