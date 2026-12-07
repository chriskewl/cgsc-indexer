# A private MusicBrainz server for CGSC Indexer

A brief for setting up a copy of MusicBrainz on Chris Kewl's WAN Proxmox server, so that CGSC Indexer (used by
Chris and by Peter Weighill, curator of the CGSC, in the UK) can look up songs without MusicBrainz.org's rate limit
of about one request a second per connection.

## Goal

An HTTPS address that answers the MusicBrainz web service (`/ws/2/...`, JSON) for anyone who sends the right access
key, and refuses everyone else. Nothing else from the server is reachable from the internet.

## What CGSC Indexer needs from it (the contract)

CGSC Indexer is set up with an address (for example `mb.example.com`) and an access key. It then sends:

- `GET https://<address>/ws/2/<path>?<query>&fmt=json`
- headers `Authorization: Bearer <access key>`, `Accept: application/json`,
  `User-Agent: cgsc-indexer/<version> ( https://chriskewl.com )`

The requests it makes, all of which must work:

| Request | Used for |
|---|---|
| `/ws/2/recording?query=recording:"<title>" AND artist:"<artist>"&limit=15&fmt=json` | searching (needs the search indexes) |
| `/ws/2/recording/<mbid>?inc=artist-credits+releases+release-groups+genres+work-rels+work-level-rels+artist-rels&fmt=json` | a recording's album, year, genre, and its work's composer and lyricist |
| `/ws/2/work/<mbid>?inc=artist-rels&fmt=json` | composer and lyricist, when the line above didn't include them |
| `/ws/2/artist/<mbid>?inc=genres&fmt=json` | the artist's genre, when the recording has none |

Answers must be exactly what MusicBrainz.org's own web service returns for the same request. CGSC Indexer reads
`401`/`403` as "the access key was refused", `502`/`503`/`504` or no answer as "out of reach", and then falls back to
MusicBrainz.org for five minutes.

A check that the server is ready (the Settings page's **Test Connection** button sends the same):

```
curl -s -H "Authorization: Bearer <access key>" \
  "https://<address>/ws/2/recording?query=recording:%22Yesterday%22%20AND%20artist:%22The%20Beatles%22&limit=1&fmt=json"
```

It must return JSON with a `recordings` list. The same request without the header must get `401`.

## The server

- **Where:** a VM (not a container) on the WAN Proxmox server, ideally on its own VLAN.
- **Size:** MusicBrainz's own Docker setup recommends a 16-thread x86-64 CPU, 16 GB RAM and 350 GB of disk for a
  copy with search, which this needs. Searching is what CGSC Indexer does most.
- **Software:** MusicBrainz's official Docker setup, `https://github.com/metabrainz/musicbrainz-docker`, following
  its README: the database import, then the search indexes. The README offers pre-built search indexes (about 60 GB
  to download) as a faster alternative to building them (about 4½ hours on 16 threads and 16 GB).
- **Staying current:** turn on replication (it needs a free MetaBrainz access token, from metabrainz.org) on its daily
  schedule. Search indexes are not updated by replication: rebuild or re-download them on a schedule (weekly is
  plenty for this use).

## Exposing it safely

Only the web service goes out, through a reverse proxy that checks the access key. The database, the search engine
(Solr) and the MusicBrainz website stay reachable only from inside the VM. musicbrainz-docker's README warns that
its Solr search service has a known privilege-escalation vulnerability (CVE-2025-24814) and should be reachable only
by your own clients.

- Bind musicbrainz-docker's web port (5000 by default) to `127.0.0.1` only, or firewall it so only the proxy reaches it.
- Put a reverse proxy in front with HTTPS. With Caddy (which gets the certificate by itself), the whole site is:

```
mb.example.com {
	@allowed {
		path /ws/2/*
		header Authorization "Bearer {$CGSC_MB_KEY}"
	}
	handle @allowed {
		reverse_proxy 127.0.0.1:5000
	}
	handle {
		respond "Unauthorized" 401
	}
}
```

  with `CGSC_MB_KEY` set in Caddy's environment to a long random key (for example the output of
  `openssl rand -hex 32`). Only `/ws/2/` requests carrying that exact key reach MusicBrainz; anything else gets 401.
- Open only port 443 (and 80, for Caddy's certificate) to the VM on the router. A DNS name pointing at the WAN
  address is needed for HTTPS.
- Optional: limit each IP to a sensible rate at the proxy, so a leaked key can't be used to hammer the server.

## Handing over

When it passes the `curl` check above, Chris enters the address and the access key in CGSC Indexer's Settings page
(**MusicBrainz server: Your own server**), presses **Test Connection**, and sends Peter the same two values.

## Licenses

MusicBrainz's core data is CC0 (public domain). The derived data, which includes genres (tags), is CC BY-NC-SA 3.0:
fine for a free, non-commercial tool like CGSC Indexer.
