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
| `gamepad.ts` | Gamepad API (standard mapping) → move / select / back, edge-triggered. |
| `tvMode.ts` | On/off state, `<html class="tv-mode">`, `useTvMode()`. |
| `components/TvNavigation.tsx` | Mounted in `App`; installs the listeners while TV mode is on. |

## Turning it on

- `?tv=1` (`on`/`true`) or `?tv=0` (`off`/`false`) on any URL — persisted.
- **Settings ▸ General ▸ TV mode**: Automatic (default) / Always on / Off.
- In **Automatic** it turns on for a TV browser user agent (Tizen, webOS,
  Android TV / Google TV, Fire TV, Chromecast, VIDAA, HbbTV, Bravia) and, for
  the session only, when a gamepad connects.

With TV mode off nothing changes for keyboard/mouse users.

## Key map

| Input | Effect |
|-------|--------|
| Arrows / D-pad / left stick | Move focus to the nearest control that way, inside the top modal layer. Nothing that way → the key is left alone (page scrolls). |
| Enter / OK / gamepad A | Native control: click. ARIA widget (`role=button` card…): its own Enter. `<select>`: open the picker. Player shell: play/pause. |
| Back / Backspace / gamepad B | Close the top overlay (dialog, sheet, menu, trailer) via its Escape handling; from a player control, return to the video; nothing open → `history.back()`. |

Fields keep the arrows they need: a text input keeps Left/Right (Up/Down leave
it), a textarea keeps Up/Down until the caret is on its first/last line, a
slider keeps the arrows along its orientation. A subtree marked
`data-tv-arrows="native"` keeps every arrow. Widgets that handle arrows
themselves (`preventDefault`) always win.

**Player**: while the shell or the video has focus, arrows keep their player
meaning (←/→ seek ±10 s, ↑/↓ volume). Once focus is on a player control, arrows
walk the controls and Back returns to the video.

## Manual checklist (no mouse)

Run on a TV browser, or a desktop browser with `?tv=1` and only the keyboard
(arrows, Enter, Backspace) or a gamepad:

1. `/login?tv=1`: arrows walk username → password → remember → buttons; disabled Sign in is skipped; the focus ring is large.
2. Home / Search / Discover grids: ← → ↑ ↓ move card by card; the focused card scrolls into view.
3. Open a modal (Download, Add torrent, Confirm): arrows never leave it; Back closes it and focus returns to the opener.
4. Open a "more actions" menu: arrows walk the items; Back closes the menu (page stays).
5. Settings ▸ General ▸ TV mode: Down passes over the select without changing it; OK opens it.
6. Player: OK = play/pause, ←/→ seek, ↑/↓ volume; Back minimizes.
7. Gamepad: connecting it (Automatic) turns TV mode on without activating anything; A/B/D-pad behave as above.

## Not in this slice (follow-ups)

- Entering the player's controls from the video with the remote (today: Tab, or a control focused before) and arrows inside the player settings popover.
- LB/RB (tab/section switching) and Start on the gamepad; auto-repeat while a D-pad direction is held.
- Per-screen RTL `keyDown` suites for every page; mouse-free run of the full checklist on real TV hardware.
- Polling the gamepad only while a pad is connected (today: one `getGamepads()` per frame while TV mode is on).
