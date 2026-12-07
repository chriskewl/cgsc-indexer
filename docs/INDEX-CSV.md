# index.csv and folders.csv

cgsc-indexer writes one `index.csv` into each folder that holds songs, and one `folders.csv` into the top folder
of the collection. Both are UTF-8 (with a byte-order mark, so Excel reads them right), comma-separated, with a
header row and Windows line endings. Players should look for the names exactly as written, in lower case.

The columns follow the [SIDAmp .SAX File Format Spec](https://github.com/chriskewl/sidamp-android/blob/main/docs/SAX-FORMAT.md)
(format version 1): the two-letter columns are the `.SAX` section and tag types, so a row holds what a `.SAX`
packed from that song would carry.

## index.csv: one row per song

A song is a `.MUS` (part 1) with any `.STR` (part 2), `.SA3`-`.SA8` (parts 3-8), `.WDS` (lyrics) and `.PIC`
(picture) of the same name. A `.SAX` file is a song of its own. If a folder holds both `NAME.MUS` and
`NAME.SAX`, each gets a row.

| Column | Meaning |
|---|---|
| `FILE` | The song's name without extension, as on disk (`Cant_Fight_this_Feeling`) |
| `SOURCE` | `MUS` for loose files, `SAX` for a `.SAX` file |
| `PARTS` | Number of music parts (SIDs): 1 mono, 2 stereo, up to 8 |
| `PART_FILES` | The song's files in part order, then the `.WDS`, separated by `;` (for a `.SAX`: `PT1;PT2`...) |
| `FL` | The `.SAX` FL byte, in hex: bits 0-2 parts - 1, bits 3-4 video, bit 5 lyrics |
| `VIDEO` | `unknown`, `PAL` or `NTSC` (loose files are always `unknown`) |
| `LYRICS` | `Y` if the song has a `.WDS` (or a WD section) |
| `TK` | Track |
| `TI` | Title |
| `AR` | Artist |
| `AL` | Album |
| `YR` | Year of the song |
| `RD` | Released: the date a `.SAX` was packaged (blank for loose files) |
| `GN` | Genre |
| `BP` | BPM |
| `CO` | Composer |
| `LY` | Lyricist |
| `AN` | Arranger (SIDranged by): the composer folder's name for loose files |
| `SY` | Synced by (who timed the lyrics) |
| `LN` | Song length in player ticks (60 a second), from a `.SAX` or a Songlengths file |
| `ME` | Music end in player ticks (from a `.SAX`) |
| `LENGTH` | `LN` as m:ss |
| `MX` | Per-part mix from a `.SAX`: one number per part, `;`-separated (0 default, 1 left, 2 right, 3 center) |
| `PI` | Classic picture type: `1` Koala, `2` Doodle |
| `PIC` | The picture's file name (`Tubular_Bells.pic`), or `(in .SAX)` |
| `PU` | C64U picture type, from a `.SAX` |
| `WR` | What wrote the `.SAX` |
| `MUS_MD5` | MD5 of the `.MUS` (or `.SAX` part 1), for matching against other lists |
| `TEXT` | The song's own description text (PETSCII, converted), lines separated by ` \| ` |
| `Q_TITLE` | The title cgsc-indexer searched MusicBrainz with |
| `Q_ARTIST` | The artist it searched with (blank if the text names none) |
| `MATCH` | How the tags were set (below) |
| `MB_ID` | The MusicBrainz recording ID used |
| `MB_SCORE` | MusicBrainz's score for that recording (0-100) |
| `SIG` | A fingerprint of the song's files (names, sizes, dates), used to notice changes |
| `STATUS` | `OK`, or the problems found (a voice that doesn't end in HLT, a picture that is neither Koala nor Doodle, parts after a gap) |

All tags are plain ASCII, 64 bytes at most, in the set the `.SAX` spec allows (space, A-Z, a-z, 0-9 and
punctuation except `\ ^ _ ` { | } ~`). Accented letters are turned into plain ones.

### MATCH

| Value | Meaning |
|---|---|
| `pending` | Not looked up yet |
| `auto` | Matched on MusicBrainz automatically (title and artist agree, score 90 or more) |
| `review` | MusicBrainz has possible matches; a person should pick one |
| `none` | MusicBrainz found nothing |
| `manual` | Set by a person in the review screen (picked from MusicBrainz or typed) |
| `original` | An original composition (its text says ORIGINAL, or a person marked it) |

## folders.csv: one row per cataloged folder

| Column | Meaning |
|---|---|
| `FOLDER` | The folder, relative to the top, with `/` (`DC_Star/No_Jacket`); `.` is the top folder |
| `CSV` | The path of its `index.csv` |
| `SONGS` | Songs in it |
| `STEREO` | Songs with 2 or more parts |
| `LYRICS` | Songs with lyrics |
| `PICTURES` | Songs with a picture |
| `MATCHED` | Songs whose MATCH is `auto`, `manual` or `original` |
| `REVIEW` | Songs whose MATCH is `review` or `none` |
| `PENDING` | Songs not looked up yet |
| `PROBLEMS` | Songs whose STATUS is not `OK` |

A player can read `folders.csv` alone to list the collection, then open only the `index.csv` files of the folders
the listener picks.
