# index.csv and folders.csv

cgsc-indexer writes one `index.csv` into each folder that holds songs, and one `folders.csv` into the top folder
of the collection. Both are UTF-8 (with a byte-order mark, so Excel reads them right), comma-separated, with a
header row and Windows line endings. Players should look for the names exactly as written, in lower case.

The columns follow the [SIDAmp .SAX File Format Spec](https://github.com/chriskewl/sidamp-android/blob/main/docs/SAX-FORMAT.md)
(format version 1): the two-letter columns are the `.SAX` section and tag types, so a row holds what a `.SAX`
packed from that song would carry.

## index.csv: one row per song

A song is a `.MUS` (part 1) with any `.STR` (part 2), `.SA3`-`.SA8` (parts 3-8), `.WDS` (lyrics) and pictures
(`.PIC`, `.PGG`, `.PJJ`) of the same name. Pictures from the CGSC pictures add-on pair with their song when copied
into its folder: `NAME_alt.pic`, `NAME_alt2.pgg` are extra pictures for `NAME`; a name cut short or with a stray
underscore still pairs when only one song fits; one picture is shared by a song's parts (`NAME_A`, `NAME_B`). A `.SAX` file is a song of its own. If a folder holds both `NAME.MUS` and
`NAME.SAX`, each gets a row.

| Column | Meaning |
|---|---|
| `FILE` | The song's name without extension, as on disk (`Cant_Fight_this_Feeling`): the `.MUS` (or `.SAX`) name. Letter case doesn't matter |
| `SOURCE` | `MUS` for loose files, `SAX` for a `.SAX` file |
| `PARTS` | Number of music parts (SIDs): 1 mono, 2 stereo, up to 8 |
| `PART_FILES` | Plain file names in the song's folder, no paths: the song's parts in order, then the `.WDS`, separated by `;`. For a `.SAX` row, just the `.SAX` file (it holds every part) |
| `FL` | The `.SAX` FL byte, in hex: bits 0-2 parts - 1, bits 3-4 video, bit 5 lyrics |
| `VIDEO` | `unknown`, `PAL` or `NTSC` (loose files are always `unknown`) |
| `LYRICS` | `Y` if the song has a `.WDS` (or a WD section) |
| `TK` | Track |
| `TI` | Title |
| `AR` | Artist |
| `AL` | Album |
| `YR` | Year of the song |
| `RD` | Released: the date a `.SAX` was packaged, `YYYY-MM-DD` (blank for loose files) |
| `SD` | SID date: when the arrangement came out, from its title card (else its `.WDS`; a `.SAX`'s own SD wins), ISO 8601 `YYYY-MM`, or `YYYY` when only the year is known. "JANUARY 1985", "JAN. '85", "01/85", "1/1985" read as `1985-01`; a full date keeps month and year; a two-digit year is 20xx if that year has already come, otherwise 19xx ("10/10/11" is `2011-10`, "(C) '58" is 1958); a date from 1980 on wins over an earlier one on the same card, and an SD before 1980 is filled in but flagged (the SID Date Before 1980 filter), since it is probably the original song's year; Halloween is 10, Christmas 12. A typed SD is never overwritten |
| `GN` | Genre |
| `BP` | BPM: how fast the SID plays, worked out from its own Sidplayer tempo (TEM, and JIF) — a whole note lasts TEM player calls — as quarter notes a minute, folded into 50-240; the tempo it plays longest when it changes. This is the tempo of what you hear, which can differ from the original record. A `.SAX`'s own BP, or one typed by hand, is kept |
| `CO` | Composer: from the song's text ("MUSIC BY…", "WORDS AND MUSIC BY…") or MusicBrainz |
| `LY` | Lyricist (who wrote the original song's words): from the song's text ("WORDS BY…", "LYRICS BY…", also in the `.WDS`) or MusicBrainz |
| `AN` | Arranger (SIDranged by): the composer folder's name for loose files |
| `SY` | Synced by (who made the `.WDS` lyrics), only for songs with lyrics: the person the title card or the `.WDS` names ("SID & EXT WDS BY…", "EXTENDED WORDS BY…", "WDS BY…" in the `.WDS`), else the arranger |
| `LN` | Song length in player ticks (60 a second): from a `.SAX`, else worked out by playing the song silently with SIDAmp's engine until every voice reaches HLT |
| `ME` | Music end in player ticks: where the last note ends for good (what GAPLESS uses), from a `.SAX` or worked out the same way |
| `LENGTH` | `LN` as m:ss, or `endless` for a song that never reaches HLT (still playing after an hour) |
| `MX` | Per-part mix from a `.SAX`: one number per part, `;`-separated (0 default, 1 left, 2 right, 3 center) |
| `PI` | The album art's picture type: `1` Koala, `2` Doodle |
| `CROP` | Blank (no picture) or the PI crop byte: where players that show square album art take the 200 x 200 square from the 320 x 200 picture: `0` middle (x 60), `1` left (x 0), `2` right (x 120). From a `.SAX`'s PI section; for loose pictures chosen automatically (the square holding the most of the drawing, the middle unless a side is clearly better) and settable in the review screen |
| `PIC` | The album art's file name, plain, in the song's folder (`Tubular_Bells.pic`, `Batman_Theme.pgg`). Blank for a `.SAX` row, whose picture is inside the `.SAX` (`PI` and `CROP` still describe it). A person can pick another of the song's pictures in the review screen |
| `PIC_ALT` | The song's other pictures, `;`-separated |
| `PU` | C64U picture type, from a `.SAX` |
| `WR` | What wrote the `.SAX` |
| `MUS_MD5` | MD5 of the whole `.MUS` file, byte for byte with its load address, in lower-case hex (for a `.SAX` row, of its part 1, which is the same bytes). SIDAmp for Android ignores a row whose `.MUS` no longer matches it, so scan a folder again after changing its songs |
| `TEXT` | The song's own description text (PETSCII, converted), lines separated by ` \| ` |
| `Q_TITLE` | The title cgsc-indexer searched MusicBrainz with |
| `Q_ARTIST` | The artist it searched with (blank if the text names none) |
| `MATCH` | How the tags were set (below). Always filled in: players treat a blank as trusted |
| `MATCH_DATE` | When `MATCH` was last set, by a lookup or by hand, in the indexing computer's local time: `2026-12-08 10:07`. Blank if not looked up yet (or set before cgsc-indexer recorded dates) |
| `VERIFIED` | `Y` when the catalog's curator has settled this song. Set only in the curator's CGSC Indexer; imports always ask before changing a Verified song |
| `MB_ID` | The MusicBrainz ID used: a recording's, or a work's (see `MB_TYPE`) |
| `MB_TYPE` | `recording` (a song matched to its original studio recording), `work` (a piece from before records, such as classical or traditional, matched to the composition: `AR` and `CO` are its composer, `YR` the year it was written, `AL` its catalog name or the larger work it's part of), or blank (not looked up, or from an older cgsc-indexer: a recording) |
| `MB_SCORE` | MusicBrainz's score for that recording or work (0-100) |
| `SIG` | A fingerprint of the song's files (names, sizes, dates), used to notice changes |
| `STATUS` | `OK`, or the problems found (a voice that doesn't end in HLT, a picture that can't be read, parts after a gap) |
| `IDX` | The row's format version (now `14`). Rows from an older cgsc-indexer are rebuilt on the next scan, keeping their matches and tags |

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
| `original` | An original composition (its text says ORIGINAL, or a person marked it). Artist and Composer are the arranger, unless the text names someone else |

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

## What SIDAmp for Android relies on

It reads `FILE`, `SOURCE`, `PART_FILES`, `MATCH`, the tag columns, `LN`, `ME`, `PIC`, `CROP` and `MUS_MD5`
(read-only), and ignores the rest. So: `CROP` blank means middle; `MUS_MD5` must match the `.MUS` byte for byte or
the row is ignored; `PART_FILES` and `PIC` are plain file names in the song's folder; `MATCH` is never blank; tags
are ASCII, 64 bytes at most. Change any of these only together with the app.

A player can read `folders.csv` alone to list the collection, then open only the `index.csv` files of the folders
the listener picks.

## Pictures

`.PIC` files are Koala (load address `$6000`) or Doodle (`$5C00`) pictures, sometimes with a few bytes of padding
from disk copies. `.PGG` is a packed Koala and `.PJJ` a packed Doodle (runs of `$FE`, value, count; a count of 0
means 256); a few `.PIC` files are packed too. A player reads the file named in `PIC` and unpacks or trims it to a
standard 10,003-byte Koala or 9,218-byte Doodle, the form the `.SAX` PI section holds.

## Keeping work safe

Before cgsc-indexer changes an `index.csv`, it copies it to `%APPDATA%\cgsc-indexer\backups\<date>\<archive>\<folder>\`
(the first change of each day). Rescans keep rows whose files haven't changed exactly as they are; a changed song
keeps its MusicBrainz match and typed tags when its music or search terms are the same, and tags set by hand
(`manual`, `original`) are always kept.
