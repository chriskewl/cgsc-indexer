<img src="assets/logo.svg" width="96" alt="CGSC Indexer logo">

# CGSC Indexer

**CGSC Indexer** (`cgsc-indexer`) catalogs the [Compute!'s Gazette SID Collection](https://www.c64music.co.uk/) (CGSC) one folder at a time.
It writes an `index.csv` into every folder, with columns that line up with the
[SIDAmp `.SAX`](https://github.com/chriskewl/sidamp-android/blob/main/docs/SAX-FORMAT.md) song format: title, artist, album, year, genre, composer, lyricist, arranger,
parts, lyrics, picture and length. It fills in what the songs themselves don't say by looking them up on
[MusicBrainz](https://musicbrainz.org/), lets you review the songs it can't settle, and plays any song so you can
check it by ear.

SIDAmp's desktop and phone players read these files, so a listener can open just the folders they want
without scanning the whole collection.

By Chris Kewl. More at [chriskewl.com](https://chriskewl.com).

## What it does

- **Catalogs each folder** into its own `index.csv`, and lists every folder with its counts in a top-level
  `folders.csv`. Pick the folders you want; the others are left alone.
- **Reads the songs:** `.MUS` (part 1), `.STR` (part 2), `.SA3`-`.SA8` (parts 3-8), `.WDS` lyrics, pictures
  (`.PIC`, `.PGG`, `.PJJ`, Koala and Doodle, kept as album art; copy the CGSC pictures add-on into the song folders),
  and existing `.SAX` files with their tags.
- **Works out every song's length** (and where its last note ends) by playing it silently with SIDAmp's engine.
- **Reads each song's own description text** (PETSCII, as Sidplayer shows it) to find the title and the artist,
  and keeps the full text in the index.
- **Looks songs up on MusicBrainz** for artist, album, year, genre, composer and lyricist. A song is matched
  automatically only when its title and artist both agree and MusicBrainz scores it 90 or more; everything else
  waits for review. It picks the original studio recording, not a compilation, live or re-recorded version, so
  the album and year are the song's first release. Pieces written before records (classical, traditional) are
  matched to the composition instead: artist = composer, year = when it was written, album = its catalog name or
  the larger work it's part of.
- **Review screen:** step through the unmatched songs, read their text, see their picture, listen, search
  MusicBrainz yourself and pick the right recording, or type the tags in. Mark original compositions as such.
- **Shares the catalog, with a curator:** the curator (Settings, Files: "I Keep the Catalog") publishes it with
  a version and marks settled songs Verified. Everyone imports it as their starting point and sends back
  **Export My Changes**: only the fields they changed, with the value each had before. When changes or someone's
  index files are imported, blanks fill in by themselves; anything that would replace a value is shown side by
  side (Keep Mine, Take Theirs, or keep a mix), like Windows asks when copying over files. Verified songs always
  ask. Every accepted change goes in import-log.csv with who suggested it.
- **Plays songs** with SIDAmp's own Sidplayer engine (ported from SIDAmp for Android), in stereo, on an emulated
  8580 or 6581.
- **Rescans only what changed:** new, edited and deleted songs are found by their files' size and date, and
  matches and hand-typed tags are kept as long as the song is still the same song.

## Download and run (Windows)

1. Download `cgsc-indexer-<version>-windows.zip` from [Releases](../../releases) and unzip it anywhere.
2. Run `cgsc-indexer.exe`. Windows may warn that it comes from an unknown publisher (it isn't signed): choose
   **More info**, then **Run anyway**.
3. Choose the CGSC folder (the one holding the composer folders), tick some folders, press **Scan**, then
   **Match**.

The window is a Microsoft Edge app window (Edge ships with Windows 10 and 11). While CGSC Indexer runs, its icon
sits in the tray by the clock. Closing the window leaves it running there (scans and matches carry on): click the
icon to open the window again, or right-click it and choose **Quit**. Settings can make closing the window quit
instead. Starting `cgsc-indexer.exe` again while it's running just opens its window.

## The files it writes

| File | Where | What |
|---|---|---|
| `index.csv` | every folder that holds songs | one row per song, with the `.SAX` tags and facts |
| `folders.csv` | the top folder | every cataloged folder with its song, stereo, lyrics, picture, matched, review and problem counts |

Both are UTF-8 CSV with a header row. The columns are described in [docs/INDEX-CSV.md](docs/INDEX-CSV.md).
File names are lower case, as players on Android and the C64 Ultimate look for them by exact name.

## MusicBrainz

cgsc-indexer contacts MusicBrainz only when you press **Match** or search in the review screen, and sends only
the song title and artist it is looking for. It stays under MusicBrainz's limit (one request every 1.5 seconds or so,
slowing down by itself if MusicBrainz says it is busy) and names
itself in every request. Answers are saved on your computer, so a song is never looked up twice. MusicBrainz data
is CC0 / CC BY-NC-SA: see [musicbrainz.org/doc/About/Data_License](https://musicbrainz.org/doc/About/Data_License).

### Your own MusicBrainz server

MusicBrainz.org allows about one request a second, so matching the whole CGSC takes about half a day. With a
private copy of MusicBrainz, matching takes minutes: in **Settings**, choose **Your Own Server**, enter its address
and access key, and press **Test Connection**. If it stops answering, CGSC Indexer uses MusicBrainz.org until it's
back. How to set one up: [docs/MUSICBRAINZ-SERVER.md](docs/MUSICBRAINZ-SERVER.md).

## Settings

The **Settings** page (top right) holds the archive folder, the MusicBrainz server (MusicBrainz.org, or your own with
an access key), the score an automatic match needs (90 by default), and the SID chip songs start on.

## Where things are kept

- The `index.csv` and `folders.csv` files: in the collection's folders.
- Settings, the MusicBrainz answers, a log, and backups of each `index.csv` before it changes:
  `%APPDATA%\cgsc-indexer`.
- Nothing else is written anywhere, and nothing is sent anywhere but MusicBrainz.

## Building

Go 1.24 or newer; no other tools. The tray library and its dependencies are kept in `third_party/`, so the build
needs no downloads.

```
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H=windowsgui" -o cgsc-indexer.exe .
```

Pushing a tag such as `v1.0R1` builds the Windows program on GitHub Actions and publishes it, zipped, as a
release (a pre-release for R and RC tags).

## Credits

- The CGSC is curated by Peter Weighill.
- Compute!'s Sidplayer was created by Craig Chamberlain and Harry Bratt.
- The playback engine is SIDAmp's clean-room Sidplayer engine, from
  [sidamp-android](https://github.com/chriskewl/sidamp-android).
- Song details come from [MusicBrainz](https://musicbrainz.org/).
- Tray icon support: [fyne.io/systray](https://github.com/fyne-io/systray) (Apache 2.0).

## License

GPLv3, like the rest of SIDAmp. See [LICENSE](LICENSE).
