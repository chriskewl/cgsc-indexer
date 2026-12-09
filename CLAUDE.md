# cgsc-indexer - notes for Claude

**CGSC Indexer** (repository and exe: `cgsc-indexer`; not SIDAmp-branded, as it is a separate tool for Chris and
Peter Weighill). A Windows tool by Chris Kewl (chriskewl.com) that catalogs the CGSC (Compute!'s Gazette SID Collection) folder by
folder into `index.csv` files whose columns match the SIDAmp `.SAX` tags, for SIDAmp's desktop and phone players.
Part of the SIDAmp family: `sidamp-cbm` (C64, the reference), `sidamp-android`.

Chris tests on Windows; you can't run it there, so say what to check after a change. Use American spelling
everywhere, on-screen text included. **Any .exe given to Chris is zipped first, never sent bare.**

## Layout
- Go, stdlib only, plus `fyne.io/systray` (tray icon) kept with its dependencies in `third_party/` (go.mod
  `replace`s them), so builds need no downloads.
- `main.go` local web server on 127.0.0.1:26464 (another free port if taken), HTTP API, jobs, startup.
  `ui.html` (embedded) is the whole window. `tray.go` the tray icon.
- `catalog.go` reading songs (.MUS text, .SAX sections, pictures), title/artist guessing, CSV, Songlengths.
  `scan.go` folders, rescans (per-song `SIG` of file names/sizes/dates), `folders.csv`.
  `petscii.go` PETSCII to text, tag cleaning, title case. `mb.go` MusicBrainz. `pic.go` Koala/Doodle to PNG.
- `assets/logo.svg` (+ `logo-32.svg`, `logo-16.svg` simplified for small sizes) is the logo: option B, a
  5.25" floppy with a catalog label, in the C64 palette. `icon.ico` is built from them (16-256 px) and used
  for the tray and the window's favicon. `tools/winres` writes `rsrc_windows_amd64.syso` (that icon, and the
  file details: CGSC Indexer, Version, Chris Kewl) from icon.ico and `Version`; the release workflow reruns it.
- `cli.go`: `cgsc-indexer match -archive DIR -server URL -keyfile FILE [-scan] [-redo] [-auto] [-since DATE]`
  for batch runs without the window. `export.go`: Export Index Files / Publish Catalog (curator: catalog.json with a
  version). `import.go`: analyze (fills vs conflicts, never writes) -> Reconcile screen -> apply; changes.csv
  (Export My Changes, field/old/new against the baseline.zip in the settings folder) merges three-way; Verified
  songs always conflict; import-log.csv records every applied change. Peter (Weighill) is the curator.
- `engine.go`, `sidchip.go`, `mixer.go` are a Go port of sidamp-android's `SidplayerEngine.kt`,
  `MusDisassembler.kt`, `SidChip.kt` and the playback parts of `MultiSidMixer.kt`. Keep them in step with the
  Android code; when the two disagree with a real C64, the C64 is right.

## Rules
- File names `index.csv` and `folders.csv`, lower case (players on Android and the C64U match exact names).
- Tags follow the .SAX spec: ASCII, 64 bytes max, no `\ ^ _ ` { | } ~`. Column meanings: `docs/INDEX-CSV.md`;
  update it with any column change.
- **Never lose Chris's work.** Rescans keep rows whose `SIG` and `IDX` are unchanged exactly as they are; a
  rebuilt row keeps its match and tags when the music (MUS_MD5) or the search terms are the same, and `manual` /
  `original` tags always. `index.csv` is backed up to `%APPDATA%\cgsc-indexer\backups\<date>\` before any change.
  Bump `RowVersion` (catalog.go) when rows gain columns or better readings, so old rows refresh.
- Planned (Chris, after the current tests; in the .SAX spec since 2026-12-09, its "Dates" paragraph): new tag/column **SD** (SID date, ID3
  TXXX "SID DATE") = when the arrangement was released, from its title card, ISO 8601: `YYYY-MM`, or `YYYY` when
  only the year is known (a bare year is NOT filled out to January). Reading: "JANUARY 1985", "JAN. '85",
  "01/85", "1/85", "1/1985" -> 1985-01; a full date (10-31-86, MARCH 17, 1987) keeps month and year; misspelled
  months count; a two-digit year is 20xx if that year has already come, else 19xx (2011-13 cards exist); an SD before 1980 is filled in but flagged (`sdEarly`), and a later date on the card wins over it; a holiday sets the month (HALLOWEEN 10, CHRISTMAS 12). The .MUS card
  wins; the .WDS date only when the card has none; a .SAX's own SD wins. Only fills an empty SD. RD stays the
  .SAX packaging date (YYYY-MM-DD), YR the original song's year; players choose how to display SD.
- Lengths: `songTiming` (mixer.go) steps the engines silently: LN = all voices halted, ME = start of the final
  stretch where every voice is halted or past its last note; endless after 1 hour (7 songs in CGSC 1.47; 36 real
  songs run 15-54 minutes).
- Credits (`songCredits`, `wdsCredits` in catalog.go): "WORDS (AND MUSIC) BY" / "MUSIC BY" name the original
  songwriters (LY, CO); "SID & EXT WDS BY", ".WDS FILE ADDED BY", "EXTENDED WORDS BY" (and "WDS BY" inside a .WDS)
  name the .WDS maker (SY). SY: title card, else .WDS, else arranger (Chris's rule). In a .WDS, $00 ends a line.
- Originals (`reOrigSong`): only explicit wording ("AN ORIGINAL COMPOSITION BY", "AN ORIGINAL SID BY", "AN
  ORIGINAL BY", a line of just "(AN) ORIGINAL"); "ORIGINAL (SID) BY" / "6 VOICE ORIGINAL BY" mean a first SID
  version of someone else's song. AR/CO = the named writer (`tidyName`), else the arranger.
- SIDAmp for Android reads index.csv: see docs/INDEX-CSV.md "What SIDAmp for Android relies on" (CROP blank =
  middle, MUS_MD5 = md5 of the whole .MUS, plain file names, MATCH never blank). Don't break those.
- Pictures: `decodePicture` (pic.go) by load address ($6000 Koala, $5C00 Doodle), trims padding, unpacks GG/JJ
  ($FE value count). Pairing rules in `listSongs`. CROP = the PI crop byte (0 middle x60, 1 left x0, 2 right
  x120, same as sidamp-android's `C64ArtRenderer.squareArt`); `autoCrop` picks it for loose pictures, a chosen
  crop is kept while the picture stays the same.
- Own MusicBrainz server (Settings): address + access key, sent as `Authorization: Bearer <key>`; no pacing, Match
  runs 3 songs at once. Errors (`fetch1`): timeout = slow (retried 3x after ~1/3/10 s), refused/502/504 = down,
  401/403 = `keyError` (stop, never fall back), 503/429 = busy (wait, honor Retry-After). A failed request goes to
  MusicBrainz.org on its own; 3 failures in a row (or an empty search index, found by the "Yesterday" canary)
  fail over until a check every 30 s (`probePath`, or the canary) answers. An error never makes a song "none": it
  stays as it was. Every request is logged to `requests.log` (host, status, ms). The server brief is
  `docs/MUSICBRAINZ-SERVER.md` (musicbrainz-docker behind Caddy; it's public, so it names no host of Chris's). Only MusicBrainz.org's
  answers are cached (keyed without the server); your server's aren't (the CGSC's would be gigabytes).
- Settings (`%APPDATA%\cgsc-indexer\settings.json`): archive, mbServer, mbKey, minScore (auto-match cutoff,
  default 90), sid (default SID chip).
- MusicBrainz.org: one request every ~1.5 s with random jitter (its limit is ~1/s per IP, averaged; going over
  declines everything with 503), doubling up to 8 s after a 503 and easing back after successes; User-Agent `cgsc-indexer/<version> ( https://chriskewl.com )`,
  answers cached in `%APPDATA%\cgsc-indexer\musicbrainz-cache.json`. Only contacted on Match or a review search.
- Timing: the player is called 60 times a second (NTSC CIA 17,045 cycles at 1,022,727 Hz, JIF shifts it by 64);
  LN/ME are player ticks.
- The window: Edge `--app` with its own profile in `%APPDATA%\cgsc-indexer\window`, else the default browser.
  Closing the window keeps the program in the tray by default (Settings: "onClose" tray|quit); with "quit", or
  with no tray, it quits when the `/api/alive` stream drops (a reload reconnects within the 4-second grace).
  Every exit goes through `quitApp` -> `systray.Quit`, so Windows removes the tray icon (never `os.Exit`: it
  leaves a ghost icon). Starting the exe while the same version runs just opens its window (`/api/show`); a
  different version is asked to quit and replaced. One window only: `showWindow` focuses the open one
  (focus_windows.go: EnumWindows by title "CGSC Indexer", restore + SetForegroundWindow), else asks it over the
  `/api/alive` stream to `window.focus()`, and ignores a repeat within 6 s while one is starting. `quitApp`
  first sends "quit" down that stream (`tellWindows`), so open windows close themselves.

## Releases
- `Version` in `main.go` (now `1.0R2`). Tags `v*` run `.github/workflows/build-release.yml`: tests, builds the
  Windows exe, zips it as `cgsc-indexer-<version>-windows.zip`, and publishes a GitHub release (a pre-release
  for R/RC tags). Chris asks for "a cut": bump `Version` and CHANGELOG.md, run `go run ./tools/winres`, commit, tag, push.
