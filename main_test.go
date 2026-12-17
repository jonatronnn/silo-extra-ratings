package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"silo-plugin-extra-ratings/metadata"
	"silo-plugin-extra-ratings/provider"
	"silo-plugin-extra-ratings/trakt"
	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	publicmanifest "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"google.golang.org/protobuf/types/known/structpb"
)

type declaredSource struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Scale   float64 `json:"scale"`
	Percent bool    `json:"percent"`
}

func declaredSources(t *testing.T) []declaredSource {
	t.Helper()
	var m struct {
		Capabilities []struct {
			Metadata struct {
				RatingSources []declaredSource `json:"rating_sources"`
			} `json:"metadata"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		t.Fatal(err)
	}
	return m.Capabilities[0].Metadata.RatingSources
}

func TestManifestLoads(t *testing.T) {
	if _, err := publicmanifest.Load(manifestJSON); err != nil {
		t.Fatalf("SDK rejects manifest: %v", err)
	}
}

func TestManifestDeclaresEverySource(t *testing.T) {
	var ids []string
	for _, s := range declaredSources(t) {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, metadata.AllRatingSources) {
		t.Fatalf("manifest declares %v, plugin reports %v", ids, metadata.AllRatingSources)
	}
}

// The Silo Rating Icons userscript finds a rating by its plain-text mark, and
// Silo's own NFO reader uses the same ids, names and scales. Pin all three.
func TestSourcesMatchNFOReaderAndUserscript(t *testing.T) {
	want := map[string]declaredSource{
		"metacritic": {ID: "metacritic", Name: "Metacritic", Scale: 100},
		"letterboxd": {ID: "letterboxd", Name: "Letterboxd", Scale: 5},
		"trakt":      {ID: "trakt", Name: "Trakt", Scale: 100, Percent: true},
	}
	for _, s := range declaredSources(t) {
		if want[s.ID] != s {
			t.Errorf("declared %+v, want %+v", s, want[s.ID])
		}
	}
	script, err := os.ReadFile("testdata/userscript_marks.txt")
	if err != nil {
		t.Skip("no userscript marks file")
	}
	for _, s := range declaredSources(t) {
		if !strings.Contains(string(script), s.Name+":") {
			t.Errorf("userscript has no mark %q", s.Name)
		}
	}
}

func TestRatingsStructShape(t *testing.T) {
	got := ratingsStruct(map[string]metadata.RatingSource{
		"metacritic": {Score: 87, Votes: 21},
		"letterboxd": {Score: 80},
	}).AsMap()
	if len(got) != 1 {
		t.Fatalf("only \"sources\" should be sent, got %v", got)
	}
	sources := got["sources"].(map[string]any)
	mc := sources["metacritic"].(map[string]any)
	if mc["score"] != 87.0 || mc["votes"] != 21.0 {
		t.Fatalf("metacritic = %v", mc)
	}
	if _, ok := sources["letterboxd"].(map[string]any)["votes"]; ok {
		t.Fatal("zero votes should be omitted")
	}
}

type harness struct {
	rs          *runtimeServer
	traktCalls  atomic.Int32
	traktStatus int
}

func newHarness(t *testing.T, mdblistKey, traktID string) *harness {
	t.Helper()
	h := &harness{traktStatus: http.StatusOK}
	jaws, err := os.ReadFile("provider/testdata/movie_jaws.json")
	if err != nil {
		t.Fatal(err)
	}
	mdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte("[" + string(jaws) + "]"))
			return
		}
		_, _ = w.Write(jaws)
	}))
	t.Cleanup(mdb.Close)
	tr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.traktCalls.Add(1)
		if r.Header.Get("trakt-api-key") != "cid" || r.Header.Get("trakt-api-version") != "2" || r.Header.Get("User-Agent") == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.URL.Path == "/search/tmdb/578":
			_, _ = w.Write([]byte(`[{"type":"movie","movie":{"title":"Jaws","ids":{"trakt":457,"slug":"jaws-1975"}}}]`))
		case r.URL.Path == "/movies/tt0073195/ratings" || r.URL.Path == "/movies/457/ratings":
			w.WriteHeader(h.traktStatus)
			_, _ = w.Write([]byte(`{"rating":7.94321,"votes":20111,"distribution":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(tr.Close)

	rs := &runtimeServer{client: provider.NewClient(), trakt: trakt.NewClient()}
	rs.client.SetBaseURL(mdb.URL)
	rs.trakt.SetBaseURL(tr.URL)
	cfg := []*pluginv1.ConfigEntry{}
	if mdblistKey != "" {
		v, _ := structpb.NewStruct(map[string]any{"api_key": mdblistKey})
		cfg = append(cfg, &pluginv1.ConfigEntry{Key: "account", Value: v})
	}
	if traktID != "" {
		v, _ := structpb.NewStruct(map[string]any{"client_id": traktID})
		cfg = append(cfg, &pluginv1.ConfigEntry{Key: "trakt", Value: v})
	}
	if _, err := rs.Configure(context.Background(), &pluginv1.ConfigureRequest{Config: cfg}); err != nil {
		t.Fatal(err)
	}
	h.rs = rs
	return h
}

func getMetadata(t *testing.T, rs *runtimeServer, ids map[string]any) (map[string]any, error) {
	t.Helper()
	pids, _ := structpb.NewStruct(ids)
	resp, err := (&metadataServer{runtime: rs}).GetMetadata(context.Background(), &pluginv1.GetMetadataRequest{ItemType: "movie", ProviderIds: pids})
	if err != nil {
		return nil, err
	}
	if resp.GetItem() == nil {
		return nil, nil
	}
	item := resp.GetItem()
	if item.GetTitle() != "" || len(item.GetGenres()) > 0 || item.GetYear() != 0 || item.GetProviderIds() != nil {
		t.Fatalf("plugin sent more than ratings: %v", item)
	}
	return item.GetRatings().AsMap()["sources"].(map[string]any), nil
}

func score(sources map[string]any, name string) float64 {
	entry, ok := sources[name].(map[string]any)
	if !ok {
		return -1
	}
	return entry["score"].(float64)
}

func TestMDBListAndTraktMerged(t *testing.T) {
	h := newHarness(t, "key", "cid")
	sources, err := getMetadata(t, h.rs, map[string]any{"imdb": "tt0073195", "tmdb": "578"})
	if err != nil {
		t.Fatal(err)
	}
	if score(sources, "metacritic") != 87 || score(sources, "letterboxd") != 80 {
		t.Fatalf("MDBList sources wrong: %v", sources)
	}
	if score(sources, "trakt") != 79.4 {
		t.Fatalf("Trakt direct should win over MDBList's 78: %v", sources)
	}
}

func TestTraktByTMDBSearch(t *testing.T) {
	h := newHarness(t, "", "cid")
	sources, err := getMetadata(t, h.rs, map[string]any{"tmdb": "578"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || score(sources, "trakt") != 79.4 || h.traktCalls.Load() != 2 {
		t.Fatalf("got %v after %d calls", sources, h.traktCalls.Load())
	}
}

func TestTraktFailureKeepsMDBListCopy(t *testing.T) {
	h := newHarness(t, "key", "cid")
	h.traktStatus = http.StatusBadGateway
	sources, err := getMetadata(t, h.rs, map[string]any{"imdb": "tt0073195", "tmdb": "578"})
	if err != nil {
		t.Fatal(err)
	}
	if score(sources, "trakt") != 78 {
		t.Fatalf("expected MDBList's Trakt 78, got %v", sources)
	}
}

func TestMDBListOnly(t *testing.T) {
	h := newHarness(t, "key", "")
	sources, err := getMetadata(t, h.rs, map[string]any{"tmdb": "578"})
	if err != nil {
		t.Fatal(err)
	}
	if score(sources, "trakt") != 78 || h.traktCalls.Load() != 0 {
		t.Fatalf("got %v, %d Trakt calls", sources, h.traktCalls.Load())
	}
}

func TestNothingConfigured(t *testing.T) {
	h := newHarness(t, "", "")
	if _, err := getMetadata(t, h.rs, map[string]any{"tmdb": "578"}); err == nil || !strings.Contains(err.Error(), "FailedPrecondition") {
		t.Fatalf("want FailedPrecondition, got %v", err)
	}
}
