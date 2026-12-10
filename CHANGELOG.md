# Changelog

## Unreleased

- Classical cards: a name over (or beside) the years the composer lived ("GIUSEPPE VERDI" / "(1813-1901)") is the
  artist. A composer's name spelled the old way ("Peter Ilyitch Tschaikowsky") is looked up through MusicBrainz's
  aliases. A piece by a composer born before 1900 (Fillmore's and Sousa's marches) is matched to the composition
  when no recording of it by him turns up. A part of a long piece ("Concerto for Clarinet Pt3") is looked up as
  the piece; its title keeps the part.
- A composer spelled the old way is found by surname: "Modest Petrovitch Mussorgsky" and "Peter Ilyitch
  Tschaikowsky" find Mussorgsky's and Tchaikovsky's pieces (when the card's spelling finds none, the title is
  searched alone and the pieces by a composer of nearly that surname kept).
- Command line: `-terms FILE` (FOLDER, FILE, TITLE, ARTIST, MB_ID, MB_TYPE) looks songs up with search terms
  chosen by hand, or matches them to the recording or work given; `match -why` shows MusicBrainz IDs, and
  `work:TITLE` lists compositions.
- Originals over reissues: the search steps back through earlier release dates until it finds the first one, and
  a recording ten years or more after the earliest (or with no date) ranks after it ("Yesterday" is the 1965
  original, not a 1991 medley album); a recording titled "Song - Live: ..." counts as live.
- A song MusicBrainz found nothing for is looked up again when a newer version reads its card differently (before,
  only songs left for review were).

- Finds the original when MusicBrainz spells the title differently ("Cats in the Cradle" finds Harry Chapin's
  1974 "Cat’s in the Cradle", not a 2010 compilation): with few answers, it asks again with the title's words
  loose. An original studio recording now ranks above a compilation even when the compilation's artist is
  spelled just like the card ("Anderson" on a 1988 Christmas album vs Leroy Anderson's 1950 "Sleigh Ride").

- Hymns, classical and traditional pieces with no composer on the card are looked up as compositions by their
  title alone ("Abide with Me": W. H. Monk's tune, with Henry Lyte's words). Taken automatically only when one
  piece from before records is clearly the one; otherwise it goes to review with those pieces listed first.
- Better reading of title cards: a title carried on to the next line ("ALL THAT THRILLS MY SOUL" / "IS JESUS",
  "THE BLOOD WILL NEVER" / "LOSE IT'S POWER"); a writer named on the title line ("THE CANNON IN D BY
  PACHELBEL"); "MUSIC BY X" or "RAGTIME TUNE BY X" gives X, not the whole line; graphic letters at both ends
  ("B DIRTY DIANA B"). The arranger's own lines ("PROGRAMMED BY…", "SIDTHESIZED BY…", his name with his town)
  and dedications ("FOR LORI") are never taken for the artist. "Cannon_in_D" is in D, not part D.

## 1.0R2 (2026-12-09)

- SID date follows the latest .SAX spec: a two-digit year is 20xx if that year has already come, otherwise 19xx
  ("10/10/11" is October 2011, "'58" is 1958). A date before 1980 is filled in but flagged, since it's probably
  the original song's year: a ⚠ in the SID Date column, a yellow SID Date box, and a "SID Date Before 1980"
  filter. A later date on the same card wins over it. SID dates already filled in or typed are kept; blank ones
  are read again on the next scan.
- A match now sets the Title too, in MusicBrainz's spelling ("Don't Rock the Jukebox", not the title card's
  "DON'T ROCK <<>> THE JUKEBOX"); pieces matched to a composition keep the card's title. Symbols standing alone
  inside a title ("<<>>") are left out. A "reprise" is another version, not the original.
- Reconcile: each conflict is saved the moment you decide it, so you can stop halfway (Stop for Now, or the ✕) and carry on later
  by importing the same file again: what you took is already in, and a suggestion you turned down (Keep Mine) is
  remembered (import-kept.json in the settings folder) and not asked again.
- Compare on the web: the search window is reused even when Edge hands it to another process of its own (as it
  does on Windows), instead of a new window for each song; it also comes to the front with each search.
- Reconcile: Play turns into Stop while the song plays, and moving to another conflict stops it.
- Command line: `-propose FILE.zip` writes what a run would change to a changes file, for Import's Reconcile
  screen, instead of changing the index files.
- Sharing with a curator. Settings, Files: **Your Name**, and **I Keep the Catalog (Curator)**.
  - The curator's **Publish Catalog** adds a catalog version (catalog.json); importing it makes it your starting
    point (baseline).
  - **Verified** (new column `VERIFIED`): the curator marks settled songs in the review screen; shown with a ✓ in
    the list, and a Verified filter.
  - **Export My Changes**: only the fields you changed from the published catalog, each with its old and new
    value, your name and the catalog version (changes.csv in a zip).
  - **Import** works out what each song would get before changing anything: blanks fill in by themselves; a value
    that would be replaced is a conflict, shown side by side with the title card, picture and player. Keep All of
    Mine, Take All of Theirs, or Review Each Conflict: Keep Mine, Take Theirs, or Keep As Shown (any mix, or your
    own typing), and "Do this for the remaining conflicts". Verified songs always come up for review. With a
    changes file only what the contributor changed counts (a BPM someone timed touches nothing else), and a value
    you changed after their copy is marked "changed since their copy". Every change goes in import-log.csv (who
    suggested it, old and new). Each conflict has "Compare on the web": the song's title and artist as read from
  it, searched on Google, YouTube or MusicBrainz in one Edge window beside CGSC Indexer's (driven through Edge's
  local debugging connection, with a profile of its own, so each search reuses it); with Follow Along it moves on
  with each conflict, and it closes when the import is done. Replaces the old Import, which took or dropped songs by rank without asking.
- **BP** (BPM) is filled from each song's own Sidplayer tempo: how fast the SID plays, in quarter notes a minute
  (a whole note lasts TEM player calls; JIF sets the call rate), folded into 50-240. It's the tempo of what you
  hear, which can differ from the original record. A .SAX's own BP, or one typed, is kept. Rows refresh on the
  next Scan (format version 11).
- New column **SD**, the SID date (.SAX spec, "Dates"): when the arrangement came out, read from its title card
  (else its .WDS; a .SAX's own SD wins), as `YYYY-MM`, or `YYYY` when only the year is known. Month names,
  abbreviations, misspellings and numbers all count ("JAN. '85", "01/85", "10-31-86", "MARCH 17, 1987");
  two-digit years are 19xx; Halloween is 10, Christmas 12. Shown in the review screen as SID Date (typing
  "03/1987" or "March 1987" saves 1987-03; something that isn't a date is refused) and as an optional column.
  Released (RD) must be a `YYYY-MM-DD` date. Rows refresh on the next Scan (format version 8), keeping matches.
- Finding the artist on the title card: "RECORDED BY" / "SUNG BY" / "HIT BY" / "SONG BY" / "VOCAL:" name the
  performer (also when the name is on the next line); "TITLE:", "BY", "COMP. BY:" before a title or name, a
  composer's years ("(1813-1901)"), and a stray letter before the title ("G ROSEANNA") are left out; "The
  Jackson 5" keeps its 5. Dates ("JIM 9-90"), descriptions ("OVERTURE", "AMERICAN FOLK DANCE") and the title
  again missing its big graphic first letters ("IENNA IFE") are never taken for the artist; the composer line
  after them is. Rows refresh on the next Scan (format version 10).
- Reading the title card: a title split over two lines ("IT WOULD TAKE" / "A STRONG, STRONG MAN"), a title
  written with its letters apart ("S U N D O W N"), a title with a word the file name leaves out ("KISSING A
  FOOL" for Kissing_Fool), and file-name additions ("-Alt-", "_Remix", "_ExtWds") are all read right.
- Finding the original: when the first 25 results hold no original studio recording, or the best one may not be
  the first, a second search asks for official album/single/EP recordings (and ones released earlier); music
  videos, early versions, alternates, outtakes and "2009 mix"es count as other versions; the artist alone ranks
  above "X feat. Artist"; a recording's date comes from its releases when MusicBrainz leaves its first release
  date out; "Dolby Atmos mix", "5.1 mix", remakes and "Songs of Surrender" versions count as other versions; and a
  live, demo or remix version is never matched automatically.
- Redo Automatic Matches replaces a match only with a surer one: a recording first released earlier, or the
  composition. A server whose index is incomplete, or a remaster ranked higher, can't undo a good match.
- Command line: `-scan` with no folders named rescans only folders that already have an index.csv (`-all` for
  every folder).

## 1.0R1 (2026-12-08) - release candidate

First release.

- Catalogs a Sidplayer collection (the CGSC) folder by folder: an `index.csv` in each folder, with columns that
  match the SIDAmp `.SAX` tags, and a `folders.csv` at the top. Catalog all folders or only the ones you pick.
- Reads `.MUS`, `.STR`, `.SA3`-`.SA8`, `.WDS`, `.PIC` (Koala and Doodle) and `.SAX` files.
- Reads each song's PETSCII description text for its title and artist; box graphics, letter-spaced titles,
  dates and the arranger's own signatures are left out of the guesses.
- MusicBrainz lookups (one a second, saved for reuse): artist, album (earliest official album), year, genre,
  composer and lyricist. Automatic only when title and artist agree with a score of 90 or more.
- Review screen: the song's text and picture, MusicBrainz search, pick a recording or type the tags, mark
  originals.
- Plays songs with SIDAmp's Sidplayer engine (ported from SIDAmp for Android): stereo, 8580 or 6581, seeking.
- Rescans only new, changed and deleted songs, keeping matches and hand-typed tags.
- Settings page: archive folder (Change, Open in Explorer), MusicBrainz server (MusicBrainz.org, or your own
  server with an address and access key, with Test Connection), the automatic-match cutoff, the default SID chip.
- Your own MusicBrainz server: no waiting between lookups; falls back to MusicBrainz.org if it's down. Setup
  brief in docs/MUSICBRAINZ-SERVER.md.
- MusicBrainz lookups are paced at about one every 1.5 seconds, at slightly random intervals, and slow down by
  themselves after a 503, so Match stays under MusicBrainz's per-connection limit.
- When MusicBrainz is busy (503) or out of reach, Match waits (5 s, doubling to 1 minute, or as long as
  MusicBrainz asks) and tries the same song again until it answers; Stop still works while it waits.
- Match with "Retry Unmatched" ticked looks up songs marked Needs Review or No Match again, asking MusicBrainz
  afresh instead of reusing the saved answers (so your own, newer server gets its say).
- If your own server's search index is empty (still loading, or being rebuilt), searches go to MusicBrainz.org
  for a few minutes instead of marking songs No Match; Test Connection says so too.
- Your own MusicBrainz server: no pacing and 3 songs looked up at once. A slow answer (30 s) is tried again 3 times;
  a failed request goes to MusicBrainz.org on its own, and only 3 failures in a row switch everything over, until a
  check every 30 seconds finds your server answering (replaces the fixed 5-minute switch). A refused access key
  stops Match with a message instead of falling back. Your server's answers aren't saved (they're fast, and the
  whole CGSC's would fill gigabytes). Every request is logged in requests.log: server, status, time.
- Every MusicBrainz error names the server it came from: "Your MusicBrainz server (mb.example.com): didn't answer
  within 30 seconds" or "MusicBrainz.org: busy (503)", in the Log, the review screen and Test Connection.
- Better search terms from the song's text: "SUNG BY" / "AS RECORDED BY" names the artist; a line under the title
  in brackets or quotes, "FROM ...", or "THEME FROM ..." is skipped when looking for the artist (the line after it
  is tried); "MUSIC GEORGE MICHAEL" searches for George Michael. Songs left at Needs Review get the new search
  terms on the next Scan and are looked up again (rows refresh: format version 7).
- An original studio recording whose title and artist both agree is matched automatically at 20 points under the
  score setting (MusicBrainz scores "Gloria Estefan and Miami Sound Machine" lower for "Miami Sound Machine").
- If your server's work search isn't working (its work index not loaded) while the rest answers, pieces are
  matched to recordings for the time being, without counting against the server.
- Settings, Files (with the archive folder): "Export Index Files…" packs every index.csv and the folders.csv into a zip beside
  the archive (`CGSC_index_2026-12-08.zip`), under the archive's folder name with its folders as they are, so it
  unzips straight into someone else's collection (like CGSC_pics). "Show in Explorer" points to it.
- Settings, Files: "Import Index Files…" takes matches from someone's export. It shows what it would
  do first. A song takes theirs only when it's worth more (by hand > automatic > Needs Review/No Match > pending):
  yours made by hand are never replaced, a song whose music differs is left alone, and only tags and the match are
  taken (your files, pictures and lengths stay as your scan read them; their crop too when the picture is the
  same). Folders you have but haven't scanned are scanned first. Each index.csv is backed up before it changes.
- Decoration around a title on the title card (":* SEALED WITH A KISS *:") is left out of the title and searches.
- The .exe carries the floppy icon and its file details (CGSC Indexer, version 1.0R1, Chris Kewl), shown in
  Explorer and under Properties > Details.
- Command line, for batch runs: `cgsc-indexer match -archive DIR -server URL -keyfile FILE [-scan] [-redo] [-auto]
  [-since "DATE"] [folder ...]`.
- An error never marks a song No Match: it stays as it was (pending stays pending), for the next Match to redo.
- Smarter matching: the original studio recording wins over compilations, live, demo, remix, karaoke and
  re-recorded versions, even when they score 100 (ranked by: title and artist agree, then original-ness, then the
  earliest first release, then score; 25 results when the artist is known, 15 for a title alone). The album is the
  first album, single or EP of its own, not a compilation. The review screen notes "live or other version" and
  "compilations only".
- Classical and traditional pieces (a composer born before 1870, or "[traditional]") are matched to the
  composition, not one of its recordings: artist and composer = the composer, year = when it was written, album =
  its catalog name or the larger work it's part of, genre = the composer's (else Classical). New column
  `MB_TYPE` (`recording` or `work`). The review screen offers compositions first.
- "Redo Automatic Matches" (under Match): looks up automatically matched songs again with the newest matching.
  A song changes only if the new lookup is automatic too; songs matched by hand and originals never change.
- Song list: click any column heading to sort by it (again to reverse, a third time for the folder's order);
  the choice is remembered. New Match Date column (`MATCH_DATE` in index.csv): when the match was last set, by a
  lookup or by hand.
- Song list: drag a heading's right edge to resize its column (remembered; double-click the edge for the default
  width). Text too long for a column ends in "…" and shows in full on hover.
- Song list: right-click the headings to choose which columns show (remembered). Besides the usual ones: File,
  Genre, Composer, Lyricist, Arranger, Synced By, Matched To (Recording or Composition), Score, Searched Title,
  Searched Artist and Source. "Default Columns" puts them back.
- Song list filters: All Songs, Needs Review (No Match), Matched, Automatic, Manual, Original, Pending, Problems.
- Picking a MusicBrainz match is quick: one request, the top pick fetched ahead, tags shown at once.
- Named CGSC Indexer, with its own logo (a 5.25" floppy with a catalog label) on the window, taskbar and tray,
  and an About page with the credits and license.
- The review screen's "Synced by" field shows only for songs with lyrics (.WDS).
- Song lengths for every song: LN (to the last HLT) and ME (where the last note ends) worked out by playing it
  silently with SIDAmp's engine; the whole CGSC 1.47 takes about 10 seconds. Songs that loop forever are marked
  `endless`.
- All the pictures from the CGSC pictures add-on, copied into the song folders: Koala and Doodle `.pic` (padded
  ones too), packed `.pgg` and `.pjj`, `_alt` extras, near-miss names, one picture shared by a song's _A/_B parts.
  New `PIC_ALT` column; pick the album art in the review screen.
- Original songs are found only when the text says so plainly ("AN ORIGINAL COMPOSITION BY…", "AN ORIGINAL SID
  BY…", a line of just "ORIGINAL"), no longer for "IN THE ORIGINAL KEY" or "ORIGINAL SID BY" (a first SID
  version of someone else's song). Their Artist and Composer are the writer the text names, else the arranger.
  Songs the old check marked original by itself go back to being looked up; ones marked by hand stay.
- Quit from the tray closes the open window too.
- Song list filters: Original and Pending (renamed from Not Looked Up).
- .SAX rows: PART_FILES is the .SAX file and PIC is blank (the picture is inside it), so both columns only ever
  hold real file names, as SIDAmp for Android expects.
- Album-art crop (the .SAX PI crop byte) in a new CROP column: read from .SAX files, chosen automatically for
  loose pictures, and set in the review screen, which now shows a now-playing preview like SIDAmp for Android
  (the square art, title and artist; the title card when there's no picture) with Left / Middle / Right.
- Synced by (who made the .WDS) filled in for songs with lyrics: from the title card or the .WDS when they name
  someone, else the arranger. Lyricist and Composer read from the song's text ("WORDS AND MUSIC BY…").
  Short names without vowels stay in capitals (CPR, DC).
- The player looks like SIDAmp for Android's: a round Play/Pause with Previous and Next song (which keep
  playing), a C64-yellow seek bar with times, volume and mute, a SID 8580/6581 chip that switches in place, and
  a Mono/Stereo chip. Space plays and pauses.
- Save button beside Save and Next: saves the tags and stays on the song, with the music still playing.
  Buttons and labels in title case.
- Refresh button for the folder list; it also looks again when you come back to the window.
- Rows written by an older version are refreshed on the next scan, keeping matches and tags. Hand-set tags are
  always kept, and each `index.csv` is backed up before it changes.
- Clicking the tray icon (or starting the exe again) brings the open window to the front, restoring it if it's
  minimized, instead of opening another window.
- Closing the window leaves CGSC Indexer in the tray (or quits, if Settings says so); the tray icon is removed
  properly when it quits; starting it again while it runs just opens the window.
- Its own window (Edge app mode). Tray icon with Open, the address in use, and
  Quit. Starting it again closes a copy already running.
