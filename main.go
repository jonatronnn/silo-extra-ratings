// Command plugin is the Extra Ratings metadata provider for Silo.
//
// It adds Metacritic, Letterboxd and Trakt ratings to titles another provider
// already identified. Metacritic and Letterboxd come from MDBList; Trakt comes
// from the Trakt API when a client ID is set, else from MDBList's copy. It
// sends nothing but those per-source ratings, so it can run beside the
// official MDBList plugin. Run it below a primary provider such as TMDB.
package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"silo-plugin-extra-ratings/metadata"
	"silo-plugin-extra-ratings/provider"
	"silo-plugin-extra-ratings/trakt"
	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	publicmanifest "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
)

// version is set at build time via -ldflags "-X main.version=...".
var version string

//go:embed manifest.json
var manifestJSON []byte

type runtimeServer struct {
	pluginv1.UnimplementedRuntimeServer

	manifest *pluginv1.PluginManifest
	client   *provider.Client
	trakt    *trakt.Client

	mu            sync.RWMutex
	mdblistActive bool
}

type metadataServer struct {
	pluginv1.UnimplementedMetadataProviderServer
	runtime *runtimeServer
}

func (s *runtimeServer) GetManifest(context.Context, *pluginv1.GetManifestRequest) (*pluginv1.GetManifestResponse, error) {
	return &pluginv1.GetManifestResponse{Manifest: s.manifest}, nil
}

func (s *runtimeServer) Configure(_ context.Context, req *pluginv1.ConfigureRequest) (*pluginv1.ConfigureResponse, error) {
	mdblistKey := configString(req.GetConfig(), "account", "api_key")
	s.client.SetAPIKey(mdblistKey)
	s.trakt.SetClientID(configString(req.GetConfig(), "trakt", "client_id"))
	s.mu.Lock()
	s.mdblistActive = mdblistKey != ""
	s.mu.Unlock()
	return &pluginv1.ConfigureResponse{}, nil
}

// Search always returns nothing. MDBList has a /search endpoint, but using it
// would put this plugin in competition with the primary provider for identity,
// which is exactly what an enrichment provider must not do. Returning an empty
// result rather than an error keeps the host's match logs clean.
func (s *metadataServer) Search(context.Context, *pluginv1.SearchMetadataRequest) (*pluginv1.SearchMetadataResponse, error) {
	return &pluginv1.SearchMetadataResponse{}, nil
}

func (s *metadataServer) GetMetadata(ctx context.Context, req *pluginv1.GetMetadataRequest) (*pluginv1.GetMetadataResponse, error) {
	request := metadata.MetadataRequest{
		ProviderIDs: stringMapFromStruct(req.GetProviderIds()),
		ContentType: req.GetItemType(),
	}
	sources, err := s.runtime.lookup(ctx, request)
	if err != nil {
		return nil, lookupStatus(err)
	}
	if len(sources) == 0 {
		// An empty item, not an error: no source having rated a title is the
		// normal case for anything obscure.
		return &pluginv1.GetMetadataResponse{}, nil
	}
	return &pluginv1.GetMetadataResponse{Item: &pluginv1.MetadataItem{
		ItemType: req.GetItemType(),
		Ratings:  ratingsStruct(sources),
	}}, nil
}

// lookup asks MDBList and Trakt at the same time and merges the answers.
//
// An MDBList failure fails the lookup, so Silo asks again later rather than
// recording a title as having nothing. A Trakt failure only costs the direct
// Trakt figure: the lookup keeps MDBList's Trakt rating, if any, and logs it.
func (s *runtimeServer) lookup(ctx context.Context, req metadata.MetadataRequest) (map[string]metadata.RatingSource, error) {
	s.mu.RLock()
	useMDBList := s.mdblistActive
	s.mu.RUnlock()
	useTrakt := s.trakt.Configured()
	if !useMDBList && !useTrakt {
		return nil, provider.ErrNotConfigured
	}

	var (
		wg          sync.WaitGroup
		traktRating *metadata.RatingSource
		traktErr    error
	)
	if useTrakt {
		wg.Add(1)
		go func() {
			defer wg.Done()
			traktRating, traktErr = s.trakt.Rating(ctx, req)
		}()
	}

	sources := make(map[string]metadata.RatingSource)
	var mdblistErr error
	if useMDBList {
		var result *metadata.MetadataResult
		result, mdblistErr = s.client.GetMetadata(ctx, req)
		if result != nil {
			for name, source := range result.RatingSources {
				sources[name] = source
			}
		}
	}
	wg.Wait()

	if mdblistErr != nil {
		return nil, mdblistErr
	}
	if traktErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		log.Printf("extra-ratings: Trakt lookup failed, keeping MDBList's Trakt rating: %v", traktErr)
	} else if traktRating != nil {
		sources[metadata.RatingSourceTrakt] = *traktRating
	}
	return sources, nil
}

// lookupStatus maps a lookup failure to the gRPC status Silo reads it by. The
// statuses follow the host's contract for bulk enrichment providers: every
// status but INTERNAL means "MDBList cannot answer right now, ask again later",
// and INTERNAL means this one title's answer was unusable. A cancelled or
// expired caller context passes through for gRPC to map.
func lookupStatus(err error) error {
	var code codes.Code
	switch {
	case errors.Is(err, provider.ErrQuotaExhausted):
		code = codes.ResourceExhausted
	case errors.Is(err, provider.ErrNotConfigured):
		code = codes.FailedPrecondition
	case errors.Is(err, provider.ErrKeyRejected):
		code = codes.Unauthenticated
	case errors.Is(err, provider.ErrUnavailable):
		code = codes.Unavailable
	case errors.Is(err, provider.ErrUnusableAnswer):
		code = codes.Internal
	default:
		return err
	}
	return status.Error(code, err.Error())
}

// The remaining MetadataProvider RPCs exist because the host calls every
// method on every provider in a library's chain. MDBList has no data for any
// of them, so each answers empty and successfully; returning an error here
// would add a failure to every match and refresh in the host.

func (s *metadataServer) GetPersonDetail(context.Context, *pluginv1.GetPersonDetailRequest) (*pluginv1.GetPersonDetailResponse, error) {
	return &pluginv1.GetPersonDetailResponse{}, nil
}

func (s *metadataServer) GetSeasons(context.Context, *pluginv1.GetSeasonsRequest) (*pluginv1.GetSeasonsResponse, error) {
	return &pluginv1.GetSeasonsResponse{}, nil
}

func (s *metadataServer) GetEpisodes(context.Context, *pluginv1.GetEpisodesRequest) (*pluginv1.GetEpisodesResponse, error) {
	return &pluginv1.GetEpisodesResponse{}, nil
}

func (s *metadataServer) GetImages(context.Context, *pluginv1.GetImagesRequest) (*pluginv1.GetImagesResponse, error) {
	return &pluginv1.GetImagesResponse{}, nil
}

func (s *metadataServer) ResolveImageURL(context.Context, *pluginv1.ResolveImageURLRequest) (*pluginv1.ResolveImageURLResponse, error) {
	return &pluginv1.ResolveImageURLResponse{}, nil
}

func (s *metadataServer) ResolveImageURLs(context.Context, *pluginv1.ResolveImageURLsRequest) (*pluginv1.ResolveImageURLsResponse, error) {
	return &pluginv1.ResolveImageURLsResponse{}, nil
}

func main() {
	manifest, err := loadManifest()
	if err != nil {
		panic(err)
	}

	rs := &runtimeServer{
		manifest: manifest,
		client:   newClient(),
		trakt:    newTraktClient(),
	}

	runtime.Serve(runtime.ServeConfig{
		Servers: runtime.CapabilityServers{
			Runtime:          rs,
			MetadataProvider: &metadataServer{runtime: rs},
		},
	})
}

// newClient builds the MDBList client with a User-Agent naming this build.
func newClient() *provider.Client {
	client := provider.NewClient()
	client.SetUserAgent(userAgent())
	return client
}

func newTraktClient() *trakt.Client {
	client := trakt.NewClient()
	client.SetUserAgent(userAgent())
	return client
}

func userAgent() string {
	ua := "silo-plugin-extra-ratings"
	if version != "" {
		ua += "/" + version
	}
	return ua
}

func loadManifest() (*pluginv1.PluginManifest, error) {
	manifest, err := publicmanifest.Load(manifestJSON)
	if err != nil {
		return nil, fmt.Errorf("load embedded manifest: %w", err)
	}

	if version != "" {
		manifest.Version = version
	}

	executablePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable path: %w", err)
	}
	binaryData, err := os.ReadFile(executablePath)
	if err != nil {
		return nil, fmt.Errorf("read executable %q: %w", executablePath, err)
	}
	checksum := sha256.Sum256(binaryData)
	manifest.Checksum = hex.EncodeToString(checksum[:])

	return manifest, nil
}

// configString reads one string field of one config entry declared in
// manifest.json's global_config_schema.
func configString(entries []*pluginv1.ConfigEntry, key, field string) string {
	for _, entry := range entries {
		if entry == nil || entry.GetKey() != key || entry.GetValue() == nil {
			continue
		}
		if raw, ok := entry.GetValue().AsMap()[field].(string); ok {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

// ratingsStruct sends only the "sources" object: {"metacritic": {"score":
// 87, "votes": 21}, ...}, scores on 0-100. The four flat keys (imdb, tmdb,
// rt_critic, rt_audience) are left to other providers. Silo keeps a source
// only because manifest.json declares it under rating_sources.
func ratingsStruct(sources map[string]metadata.RatingSource) *structpb.Struct {
	perSource := make(map[string]any, len(sources))
	for name, source := range sources {
		entry := map[string]any{"score": source.Score}
		if source.Votes > 0 {
			entry["votes"] = float64(source.Votes)
		}
		perSource[name] = entry
	}
	return structFromMap(map[string]any{"sources": perSource})
}

// stringMapFromStruct reads the external IDs the primary provider resolved.
// Keys are normalised because the plugin only ever looks two of them up by
// name, and a host or third-party client that sent "IMDB" should not silently
// park the provider.
func stringMapFromStruct(value *structpb.Struct) map[string]string {
	result := make(map[string]string)
	if value == nil {
		return result
	}
	for key, raw := range value.AsMap() {
		text, ok := raw.(string)
		if !ok || text == "" {
			continue
		}
		result[strings.ToLower(strings.TrimSpace(key))] = text
	}
	return result
}

func structFromMap(value map[string]any) *structpb.Struct {
	if len(value) == 0 {
		return nil
	}
	result, err := structpb.NewStruct(value)
	if err != nil {
		return nil
	}
	return result
}
