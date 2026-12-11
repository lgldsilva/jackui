# TV mode — remote / D-pad / gamepad navigation (#202, phase C)

## What it is

A client-side mode for TV browsers, remotes and gamepads. When it is on, the
arrow keys move focus **spatially** (by on-screen layout) instead of scrolling,
OK/Enter activates, and Back closes the top layer. It is implemented without a
dependency, in `web/src/lib/tv/`:

| File | Role |
|------|------|
| `spatialNav.ts` | Pure geometry: scores candidate boxes per direction (travel + 2 × cross-axis offset). |
| `tvNavigation.ts` | DOM layer: top layer / scope, which arrows a field keeps, focus move, Back, OK. |
| `gamepad.ts` | Gamepad API (standard mapping) → move / select / back / section / menu / volume; edge-triggered, D-pad/trigger auto-repeat, polled only while a pad is connected. |
| `padActions.ts` | Gamepad-only actions: LB/RB sections, Start, LT/RT volume. |
| `tvMode.ts` | On/off state, `<html class="tv-mode">`, `useTvMode()`. |
| `components/TvNavigation.tsx` | Mounted in `App`; installs the listeners while TV mode is on. |

## Turning it on

- `?tv=1` (`on`/`true`) or `?tv=0` (`off`/`false`) on any URL — persisted.
- **Settings ▸ General ▸ TV mode**: Automatic (default) / Always on / Off.
- In **Automatic** it turns on for a TV browser user agent (Tizen, webOS,
  Android TV / Google TV, Fire TV, Chromecast, VIDAA, HbbTV, Bravia) and, for
  the session only, when a gamepad connects. When that pad is what turned it
  on (a desktop browser in Automatic), a discreet `info` toast confirms it and
  points at Settings ▸ General to turn it off. It uses the app's
  shared toast stack (`components/Toast.tsx`: bottom-right, `role=status`,
  gone after ~4 s, takes no focus) and shows once per session — nothing when
  the mode was already on (TV browser, Always on), is Off, or a second pad
  connects. A pad seen while Off and a later switch to Automatic turns the
  mode on silently — the user chose it. The toast stack is marked
  `data-tv-skip`, so arrows never walk into it (focus there would drop to
  `<body>` when it vanishes).

With TV mode off nothing changes for keyboard/mouse users.

## Key map

| Input | Effect |
|-------|--------|
| Arrows / D-pad / left stick | Move focus to the nearest control that way, inside the top modal layer. Nothing that way → the key is left alone (page scrolls). |
| Enter / OK / gamepad A | Native control: click. ARIA widget (`role=button` card…): its own Enter. `<select>`: open the picker. Player shell: play/pause. |
| Back / Backspace / gamepad B | Close the top overlay (dialog, sheet, menu, trailer, player ⚙ popover) via its Escape handling; from a player control, return to the video; nothing open → `history.back()`. |
| Gamepad LB / RB | Previous / next section of the primary navigation (wraps). Inside a modal only a strip of that modal counts — the page behind never switches. |
| Gamepad Start | Player expanded: play/pause. On a page: focus the current section in the primary navigation. Under any other modal: nothing. |
| Gamepad LT / RT | Player expanded: volume −/+ 10 % (RT also unmutes).  Pads whose browser maps the triggers as axes only (e.g. some Firefox/Linux setups) get no LT/RT. |

Holding a D-pad direction (or the stick), LT or RT repeats after 400 ms, then
every 150 ms; other buttons never repeat. D-pad and stick held the same way
count as one input. The Gamepad API is polled once per frame
only while a pad is connected — the loop parks when the last one goes away and
resumes on the next `gamepadconnected`.

Back closes an overlay by sending it a synthetic Escape. That event is marked
handled (`defaultPrevented`) before anyone sees it: overlay closers act on the
key wherever they listen, while page-level Escape handlers that honour
`defaultPrevented` (Local's "clear the selection") stay out of it.

LB/RB act on a `data-tv-sections` strip whose entries carry `data-tv-section`;
the current one is the entry with `aria-current` / `aria-selected`. The primary
navigation (`NavHeader`) is marked; any tab-like strip can opt in the same way.
A strip outside the viewport (the closed mobile drawer) does not count.

Fields keep the arrows they need: a text input keeps Left/Right (Up/Down leave
it), a textarea keeps Up/Down until the caret is on its first/last line, a
slider keeps the arrows along its orientation. A subtree marked
`data-tv-arrows="native"` keeps every arrow; one marked `data-tv-skip` is never entered. Widgets that handle arrows
themselves (`preventDefault`) always win.

**Player**: while the shell or the video has focus, ←/→ keep their player
meaning (seek ±10 s) and ↑/↓ enter the controls (↑ the header, ↓ the toolbar —
a remote has no Tab key). Volume: the remote's own volume keys, LT/RT on a
gamepad; when no control lies that way ↑/↓ still reach the player (volume). Once focus is on a
player control, arrows walk the controls and Back returns to the video. With
the ⚙ settings popover open (a `role=dialog` without `aria-modal`), arrows from
its trigger enter it and stay inside it until Back closes it.

## Manual checklist (no mouse)

Run on a TV browser, or a desktop browser with `?tv=1` and only the keyboard
(arrows, Enter, Backspace) or a gamepad:

1. `/login?tv=1`: arrows walk username → password → remember → buttons; disabled Sign in is skipped; the focus ring is large.
2. Home / Search / Discover grids: ← → ↑ ↓ move card by card; the focused card scrolls into view.
3. Open a modal (Download, Add torrent, Confirm): arrows never leave it; Back closes it and focus returns to the opener.
4. Open a "more actions" menu: arrows walk the items; Back closes the menu (page stays).
5. Settings ▸ General ▸ TV mode: Down passes over the select without changing it; OK opens it.
6. Player: OK = play/pause, ←/→ seek, ↓ reaches the toolbar and ↑ the header; ⚙ opens settings whose items the arrows walk; Back closes ⚙, then returns to the video, then minimizes.
7. Gamepad: connecting it (Automatic, desktop browser) turns TV mode on without activating anything and shows the "TV mode is on" toast once; A/B/D-pad behave as above; holding the D-pad keeps moving; LB/RB switch sections; Start jumps to the menu (play/pause in the player).

## Tests

- `web/src/lib/tv/*.test.ts` — geometry, mode resolution, gamepad mapping / repeat / polling.
- `web/src/components/TvNavigation*.test.tsx` — layers, Back, fields, player, popover, LB/RB/Start, gamepad auto-enable toast.
- `web/src/pages/*.tv.test.tsx` — per-screen keyDown suites (Home, Search, Discover, Library, Favorites, Downloads, Local) on a column layout from `web/src/test/tvHarness.ts` (DOM-order reachability, not geometry — that is `spatialNav.test.ts` and `TvNavigation*.test.tsx`).
- `web/e2e/tv.smoke.spec.ts` — Playwright smoke on `/login?tv=1`.

## Still open (#370)

- Mouse-free run of the full checklist on real TV hardware (Tizen / webOS / Android TV) — needs a human with the devices.
