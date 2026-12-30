# Play on a TV

JackUI can tell a DLNA television to play a video: pick the TV in the player,
then pause, seek and stop from the browser. The TV fetches the video straight
from the server; the browser tab may be closed.

Off by default. It runs only on the **primary** node and needs auth.

**Status.** Tried on one LG 49UJ6525 (webOS 3.5): H.264 and HEVC in MKV, start
at a position, pause, seek, stop and an SRT subtitle. Confirm it on each other
model before relying on it.

## What a TV must do

- DLNA/UPnP `AVTransport` renderer ("DMR") reachable over IPv4. This is not
  Chromecast, Miracast or AirPlay.
- Play the file as it is. Nothing is transcoded, and only `.mp4`, `.m4v` and
  `.mkv` are offered. Whether HEVC, DTS or 4K plays depends on the model.
- Audio tracks and embedded subtitles are switched with the TV's own remote.
  The subtitle chosen in the player goes along when it is a SRT/WebVTT file of
  the torrent or an OpenSubtitles one (converted to SRT). An uploaded file or
  ASS does not. The player's subtitle sync offset goes with it (positive delays
  the cues, negative advances them), applied when a new transmission starts:
  cues before the beginning are dropped and none starts before zero.

## Turning it on

| Variable | Meaning |
|---|---|
| `JACKUI_CAST_ENABLED` | `true` turns it on |
| `JACKUI_CAST_MEDIA_URL` | How the **TV** reaches the media port: `http://<LAN IPv4>:<port>` |
| `JACKUI_CAST_MEDIA_ADDR` | Where to listen; default `:<port of the URL>` |
| `JACKUI_CAST_SUBNET` | The TVs' network, e.g. `192.168.1.0/24` (private, /16 or smaller) |

A bad value keeps the feature off and is logged at start.

1. Set the variables and publish the media port **on the LAN address only**,
   e.g. `- "192.168.1.10:8990:8990"` under `ports:`. Never forward it on the
   router and do not put it behind the public reverse proxy.
2. Both directions must work: server → TV (its control port) and TV → server
   (the media port). **Behind gluetun** (`network_mode: container:gluetun`) the
   port is published on the gluetun container, and gluetun must also allow
   both: `FIREWALL_INPUT_PORTS=<port>` and
   `FIREWALL_OUTBOUND_SUBNETS=<subnet>`. The TV must see its own address
   preserved: a proxy or NAT that hides the source address makes every video
   request a 404. Tried with this project's TV code in gluetun's network, on a
   port gluetun already published: both directions worked, address preserved.
3. Settings → Streaming → **TVs on the network**: add the address of the TV's
   description (`http://<ip>:<port>/….xml`; a DLNA browser shows it) and who
   may use it. Administrators may use every TV. Reserve the TV's IP address in
   the router.

The TV is contacted when its address is new or on **Check the TV again**, which
approves the device found there (a replaced TV). Changing only the name or the
people works with the TV off.

There is no discovery: JackUI only contacts the addresses registered here.
The **port** may change, though: an LG webOS was found on another one the next
day. When the registered port refuses the connection, or something else
answers there, JackUI asks for the same description on ports 1024-4999 of that
same IP address, accepts only the approved identity (UDN) and saves the new
address. This happens when somebody plays on the TV and on **Check the TV
again**, which also takes along what is playing there. An edit saved by somebody
else since the page was loaded, or during the check, is not overwritten: the
save is refused (`changed`). A
TV that is off is not searched, and a new IP address is not found:
that is what the reservation in the router is for.

## Security

- The media port serves **only** `/m/<token>/video.<ext>` and
  `/m/<token>/sub.srt`: neither the interface nor the API. The token is random,
  belongs to one session, works only from that TV's address and dies with the
  session, answers in progress included.
- The video crosses the LAN **unencrypted**: these TVs do not take HTTPS from a
  private server. Whoever can listen to the LAN can see it.
- The server only connects to IPv4 addresses inside `JACKUI_CAST_SUBNET`, never
  to itself, without proxies or redirects, and with bounded answers.
- The right to the content and to the TV is checked again every 2 seconds, and
  losing either stops the TV. Not available in incognito mode.
- DLNA has no authentication: any device in the LAN can also command the TV.

## How a session behaves

- One session per TV address. The TV stays reserved for a moment after a
  session: a command without an answer may still arrive, and must not hit the
  next video.
- An error answer to "play" is not believed: some TVs answer an error and play.
  What counts is the position moving.
- A TV that says it is playing but stays at zero for 8 seconds gets a pause and
  a play, up to 3 times: that LG hangs on the first frame of every video after
  the first. Expect about 15 seconds until the picture moves.
- A session ends when the film ends, somebody stops it here or on the TV,
  another video takes over (which is left alone), the TV is silent for 2
  minutes, stuck for 3 or paused for an hour, or the server stops.
- The player here stays paused meanwhile, and gets the TV's position when the
  session ends. Progress reaches "Continue watching" while the player is open.
- Sessions live in memory. A server restart stops the TV if it can.

## API

| Route | |
|---|---|
| `GET /api/cast/devices` | `{enabled, devices: [{id, name, busy, session?, mine}]}`; `session` only to its owner and to administrators, who may stop it |
| `POST /api/cast/sessions` | `{deviceId, infoHash, fileIndex, position, sidecarIndex?, subtitleFileId?, subtitleOffsetMs?}` → 202 + session; `subtitleOffsetMs` is an integer, positive delays the subtitle |
| `GET /api/cast/sessions/:id` | `state`: `starting`, `playing`, `paused`, `ended` (+ `reason`) |
| `POST /api/cast/sessions/:id/command` | `{action: pause\|resume\|seek, position}` → 202 |
| `DELETE /api/cast/sessions/:id` | stop → 202 |
| `GET/POST /api/admin/cast/devices`, `PUT/DELETE …/:id` | registration (administrators); `{name, location, users, verify?}`, and on PUT the `version` the list gave (it ignores the port; 409 `changed` when old or missing). A PUT without `location` keeps the address |

Refusals carry a stable `code`. Where the feature is off, the two lists answer
`enabled: false` and the other routes do not exist.
