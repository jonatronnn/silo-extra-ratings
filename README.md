# Silo Extra Ratings plugin

Adds **Metacritic**, **Letterboxd** and **Trakt** ratings to the movies and
shows in your Silo library.

| Source | Where it comes from | Shown as |
| --- | --- | --- |
| Metacritic | MDBList (Metascore) | `87` |
| Letterboxd | MDBList (films only) | `4.0` (out of 5) |
| Trakt | Trakt API if you add a client ID, otherwise MDBList | `79%` |

The plugin sends only these three ratings and nothing else, so it can run
alongside the official MDBList plugin (which gives IMDb, TMDB and Rotten Tomatoes).

## Install

### From a plugin repository (gets updates)

In Silo, go to **Settings > Plugins**, add a repository and paste this address
(not the GitHub page link):

```
https://raw.githubusercontent.com/jonatronnn/silo-plugins/main/catalog.json
```

That's the catalog of all my Silo plugins
([silo-plugins](https://github.com/jonatronnn/silo-plugins)). Extra Ratings then
shows up in the plugin catalog, and Silo offers each new release as an update.
This repo's own `catalog.json` works too, for Extra Ratings alone.

### From a file

1. Download the binary that matches your server from the
   [latest release](https://github.com/jonatronnn/silo-extra-ratings/releases/latest).
   In Silo, go to **Settings > Plugins > Install from a file > Choose plugin file...**,
   pick it, then click **Upload**:
   - `silo-extra-ratings-linux-amd64`: most PCs, NAS boxes and VPSs (the snap on x86)
   - `silo-extra-ratings-linux-arm64`: Raspberry Pi 4/5 and other ARM boards
   - `silo-extra-ratings-darwin-arm64`: Apple Silicon Mac
   - `silo-extra-ratings-freebsd-amd64`: TrueNAS CORE and other FreeBSD systems
   - `silo-extra-ratings-freebsd-arm64`: FreeBSD on ARM
2. Open the plugin's settings:
   - **MDBList API key** (free, from mdblist.com > Preferences > API). This
     gives you Metacritic and Letterboxd. You can use the same key as the
     official MDBList plugin, but both plugins then share its 1000 requests a day.
   - **Trakt client ID** (optional, free). Go to trakt.tv/oauth/applications
     > New application, use any name and the redirect URI
     `urn:ietf:wg:oauth:2.0:oob`, then copy the **Client ID**. Without it,
     Trakt ratings come from MDBList's copy, which Trakt stopped updating.
3. In each movie and TV library's metadata provider list, check that **Extra
   Ratings** sits below your main provider (TMDB). Silo adds it to the end
   when you install it.
4. Under **Settings > Library & Metadata > Ratings**, tick Metacritic,
   Letterboxd and Trakt.
5. Silo's hourly **Bulk Metadata Enrichment** task works through your existing
   library, 100 titles per MDBList request. To start it right away, run it
   from **Settings > Tasks**. New titles get the ratings when they're matched.

## Silo shows three ratings per title

Silo's title pages show three ratings at most: IMDb, TMDB, then the first
extra source you ticked. That limit is set in Silo's server code. The
[**Silo Rating Icons**](https://github.com/jonatronnn/silo-rating-icons) userscript (1.3 or later) adds the rest to the same row
and shows each source's logo.

## Build from source

Needs Go 1.26 or later. Run `go test ./...`, then
`go build -trimpath -ldflags="-s -w -X main.version=0.1.0" -o plugin .`

Or `make build-all` to build every platform into `dist/`.

## Releasing

Bump `version` in `manifest.json`, add notes in
`.github/release-notes/v<version>.md` (optional), then run **Actions > Release
> Run workflow** with the version, e.g. `0.1.0`. It runs the tests, builds every
platform and publishes the binaries with a `SHA256SUMS` file on a release
tagged `v<version>`.

## Licence and credits

AGPL-3.0-only, see [LICENSE](LICENSE). Based on Silo's official
[MDBList plugin](https://github.com/Silo-Server/silo-plugin-metadata-mdblist)
(AGPL-3.0).

Ratings are fetched at run time with your own MDBList key and Trakt client ID,
for your own server. Metacritic, Letterboxd and Trakt don't allow their
ratings to be redistributed, so don't republish the data. Metacritic,
Letterboxd, Trakt and MDBList are trademarks of their owners; this
project isn't affiliated with or endorsed by any of them.
