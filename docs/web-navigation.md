# Web navigation guide

These are the browser controls in navigation order. Some depend on the server,
the active profile, device capabilities or an administrator's settings. The
saved titles and channel stars still use the same account data.

Home uses two horizontal rows on a wide screen. On phones and in windows
taller than they are wide, Live TV spans the top and the other tiles pair up
below it. Upright tablets keep the wider margins and the Live TV shortcuts.

Posters and wide cards show one line of title below the picture. Long titles
scroll after a second while you hover, focus the card or hold it by touch.
Release to stop without opening the card. With reduced motion, the whole
title wraps instead.
An episode includes its season and episode number when available. On a TV with
only a remote and a side panel, upright posters have no visible caption.
The panel names the focused poster immediately, even if details fail to
load. Wide cards and channels always keep their names.
Home's tile artwork stays decorative.

On upright phones, live playback controls sit above the channel list.
The first row controls playback and channel changes. The second row
has volume, settings and the available audio and video outputs. When you
fall behind live TV, the Live badge beside the time becomes Jump to live.

## Shortcuts and changes in steps

Count one step for each activation from Home, excluding typing, scrolling and
directional moves. A long press or right-click counts as one activation.

- Opening a card from an old Home row usually takes one more step through
  Continue watching, Suggestions, Channels or Sports. A channel or game
  reached through the Live TV menu can take two extra steps.
- On a TV, select Live TV to open Guide on the channel shown. Play/Pause
  starts that channel immediately. In Settings → Live TV & Home → TV guide,
  Open Live TV On lets you choose Guide, Channels or Last channel for this
  TV. The TV layout applies to screens at least 1100 CSS pixels wide with
  no primary pointer. On phones, tablets and computers, tap or click to play.
  If there is no channel to show, the play shortcut opens Guide.
- Home chooses the newest recent channel, then the first saved channel, then
  the first visible channel in guide order. An empty personal history counts
  as no history. Only older servers without personal recents use this
  browser's history. Hold the tile for shortcuts, including Play on a TV.
  Guide takes two steps through the phone menu or dock and one on a computer.
- The TV guide keeps groups on the left. Rest on a category to filter
  the channels. Right enters the rows. Left past the channel and its star
  returns to the groups. Sports, Recordings and Edit categories open
  their own pages when selected.
- Saved and the full Movies and Shows walls take one step. Opening Filter
  adds one for sorting, a decade or a kind-specific search. Upcoming releases
  and streaming shelves each have their own tab.
- More adds one step for secondary title actions. During live TV on a TV or
  computer, Select opens the list on the playing channel beside the picture.
  Above them are Guide, Sports, Recordings when available, Save, Controls
  and Leave live TV. Full screen is on the picture. Space and the remote's
  play button work directly.
- Leave live TV stops playback and goes Home. Back and Close player stop
  playback and return to the card you opened, even after a channel
  change or a recording gains a new resume position. Back closes an open
  mini guide, list or inline Guide first.
- On the playing picture, Up or Down opens a three-channel mini guide.
  The picture stays full size and keeps playing. Up and Down move through
  channels. Up past the first channel reaches the groups. Left and Right
  move through programs for about two hours ahead. Select watches the
  highlighted channel. Back or 15 seconds without a press closes the guide
  and leaves the current channel playing.
- Channel Up and Page Up go straight to the next channel. Channel Down and
  Page Down go to the previous one. The mini guide and channel keys follow
  channel numbers within the list you played from, even when Search or Saved
  shows a different order. Playing from the guide keeps its displayed order,
  including custom groups and favorites first. If the list has only one
  channel or lacks the playing channel, the player loads the full guide
  order without restarting playback. Hidden channels are skipped.
  During a rapid sequence, only the final choice opens.
- If a channel cannot play after automatic retries, the player shows why.
  Select Retry or press Play/Pause to try again. Up and Down still open
  the mini guide. On a TV, Other channels opens the list. Back or Close
  player leaves playback.
- Upright phones and tablets show a 16:9 picture at the top. During live TV,
  the program, Save, Leave live TV, Channels and Guide are below it. Tap
  Controls on the picture for playback settings. Swipe the picture sideways
  to change channels or pull it down to open the small player. Tap the
  small player to expand it. Back from the inline Guide returns to Channels
  and keeps live TV playing. Guide opens with the current and next programs.
  Grid switches views in place. Guide follows the server's pages to the
  playing channel. If it's hidden or absent, the guide starts at the first visible
  channel instead.
- On a wide screen, changing places may require returning to Home first.
  Phones have direct dock links. The Search field and the phone keyboard
  work alongside the wide screen's on-screen keys.

| Action from Home | Earlier | Now |
|---|---:|---:|
| Resume or play the next episode | 1 | 2 |
| Open or dismiss a Ready item | 1 | 2 |
| Open a suggested or saved title, collection or daily pick | 1 | 2 |
| Play a suggested or saved title through its details | 2 | 3 |
| Play a specific channel other than the last one | 1 from a row | 2 via dock or wide shortcut, 3 via hold |
| Play a game from Games on now | 1 | 2 via wide shortcut, 3 via hold or dock |
| Open the phone guide with a recent channel | 1 | 2 |
| Open the entire movie or show grid | 2 | 1 |
| Sort, select a decade or show only saved titles of one kind | 2 | 3 |
| Submit a search from the library | 2 | 3 |
| Open a title from Coming soon or Stream now | 2 | 3 |
| Open a result after typing a search | 3 | 2 |

For secondary actions, count from the title. Mark played, Trailer, Keep and
Report take two activations through More, up from one. Confirmation and
permission checks still follow. Versions remain in the player, and deletion
remains on recording rows.


## Browser, account and navigation

| # | Feature | Where to find it |
|---:|---|---|
| 1 | Launch animation | Before entry, with skip and reduced motion, ending on the current page |
| 2 | Server retry and status | Startup alert and Check the server |
| 3 | Login redirects | /login with safe return address |
| 4 | Password, remembered username and single sign-on | Sign-in screen |
| 5 | Accept an invitation | /join with invitation in the fragment |
| 6 | Pairing, permissions, profile and errors | /pair and Account → Pair a TV |
| 7 | Who's watching, PIN and management | Launch picker or profile menu |
| 8 | Profile menu and account links | Home or Settings header |
| 9 | Switch confirmation, recovery and other tabs | Full-screen switch cover |
| 10 | Kids locks and exemptions | Settings, Pair and sign-out gates |
| 11 | Permission checks | Record, Keep and Report at the point of use |
| 12 | Computer navigation | Home tiles, wordmark, profile, Settings and clock. Back to change places |
| 13 | Phone navigation | Header plus Home, Live TV, Movies, Shows, Saved and Search dock |
| 14 | Ready count | Suggestions, or Saved for finished recordings without Suggestions. Opening the notices clears the count |
| 15 | Theme before first paint | Appearance, with Color Tiles as default |
| 16 | Old library redirects | Existing library and show query aliases |
| 17 | Page addresses | All retained. New pages at /live, /continue and /suggestions |
| 18 | Unknown address | Go to Home |
| 19 | Skip, focus and scroll | Skip link and Back to the originating page |
| 20 | Pending sign-out and retries | Session recovery on reconnect |

## Home and rows

| # | Feature | Where to find it |
|---:|---|---|
| 21 | Order, visibility and added rows | Settings → Live TV & Home, applied within each destination |
| 22 | Resume and next episode | Continue watching. Channels moved to Live TV |
| 23 | Ready notices and dismissal | Suggestions → Ready for you. Without Suggestions, finished recordings appear in Saved and Recordings |
| 24 | Unfinished and unstarted shows | Suggestions → Unfinished shows |
| 25 | Your channels and guide link | Live TV → Channels |
| 26 | Games and Sports link | Live TV → Sports, above the schedule |
| 27 | Saved title shelf and See all | Suggestions → Saved, with full wall at Saved |
| 28 | Featured lists | Suggestions |
| 29 | Collection fans, counts and membership | Suggestions and Movies → Collections |
| 30 | Highest rated unwatched and See all | Suggestions → Top rated you haven't seen |
| 31 | Recent movies and See all | Suggestions → New movies |
| 32 | Recent episodes and See all | Suggestions → New episodes |
| 33 | Personal recommendations and ownership badges | Suggestions → Because you watched |
| 34 | Daily pick and Play | Suggestions → Today's pick |
| 35 | Computer row artwork and progress | Focused card preview beside the wall |
| 36 | Disconnected library and Sources link | Home above the tiles, with admin and member guidance |
| 37 | Loading, retry, hidden rows and empty state | Named tiles, retry on press and Home → Add IPTV for admins without sources |
| 38 | First run, channel selection, subtitles, skip and save | Home setup dialog for eligible profiles |
| 39 | Recent and last channel | Home Live TV shortcut and Channels → Recent |

## Library and Saved

| # | Feature | Where to find it |
|---:|---|---|
| 40 | Movies landing | Movies → All |
| 41 | Shows landing | Shows → All |
| 42 | Search within a kind | Filter → Search movies or Search shows |
| 43 | Sort, unwatched, saved and decade | Filter on either wall |
| 44 | Genre shortcuts and counts | Scrollable genre names and Filter → Genre |
| 45 | Upcoming releases and badges | Coming soon on the kind wall |
| 46 | Streaming shelves | Stream now on the kind wall |
| 47 | Decade shortcuts and counts | Filter → Decades |
| 48 | Full grid and pagination | All on each wall |
| 49 | Genre, category and other grid controls | Filter |
| 50 | Saved within a kind | Filter → Saved, with existing favorites query |
| 51 | All saved titles, movies or shows | Saved → Movies and shows |
| 52 | Collection summary, Home and grid | /collections/:ref |
| 53 | Loading, empty, partial results and retry | In the relevant wall or collection |

## Titles

| # | Feature | Where to find it |
|---:|---|---|
| 54 | Movie artwork, facts, sources, warnings, credits and synopsis | Title screen or phone sheet, with credits below related titles |
| 55 | Play, resume, progress and restart | Title playback buttons |
| 56 | Show play and next episode | Show playback buttons |
| 57 | Season selection and episode states | Show → Episodes |
| 58 | Upcoming title notice and save | Title release label and Save |
| 59 | Save, mark played and trailer | Save on the title. Mark and trailer under More |
| 60 | Local and external trailers | More → Trailer, in player or dialog |
| 61 | Keep requests, status, limits and errors | More → Keep in the library |
| 62 | Issue types, note, send and cancel | More → Report a problem |
| 63 | Similar titles and fallback | More like this |
| 64 | Missing, loading and retry | Title screen and library links |

## Search

| # | Feature | Where to find it |
|---:|---|---|
| 65 | Query, autofocus, submit and kind filters | Search field and switches, plus on-screen keys on wide screens |
| 66 | Counts, jump links and grouped results | Beside the letters or below the field |
| 67 | Live refresh, hidden channels and stepping order | Search → Live TV results |
| 68 | Expand up to 100 per kind | Show more in each group |
| 69 | Incomplete search and retry | Results status and Search again |
| 70 | Dialog matches and playback | Lines below title results when supported |
| 71 | Assistant, follow-ups and actions | Describe it under the keyboard or phone field when supported |

## Live TV and guide

| # | Feature | Where to find it |
|---:|---|---|
| 72 | Guide and tabs | Select Live TV on a TV, use Home → Live TV shortcuts or phone dock → Live TV → Guide. /channels stays the guide |
| 73 | Program details and watch or record actions | Guide header beside the selected picture |
| 74 | Channel rows, program cells, badges and timeline | Guide grid |
| 75 | Remote navigation, time jumps, record and play keys | Guide grid |
| 76 | Saved and category filters | Left column on a TV, Guide filter line elsewhere |
| 77 | Category editing and return | Guide → Edit categories |
| 78 | Earlier, Now, Later and automatic time follow | Guide time controls |
| 79 | Pagination, incomplete results, retry and empty states | Guide list or grid |
| 80 | One-off, recurring and shared recording actions | Guide details and phone program sheet, subject to recording access |
| 81 | Phone now and next list and channel controls | Default phone Guide. Live playback also has Channels and an inline Guide |
| 82 | Channel schedule shortcut | Hold the phone channel row or tap its chevron |
| 83 | Channel schedule and program actions | Phone Guide grid with grid and channel parameters |
| 84 | Save channel and rollback | Guide star, shared with Settings |
| 85 | Replay and start-over links | Guide program → Player with existing time parameters |

## Sports

| # | Feature | Where to find it |
|---:|---|---|
| 86 | Live, followed teams and sport filters | Sports filter line |
| 87 | Followed teams and add | Phone Sports team strip |
| 88 | Team search and follow | Sports → Teams |
| 89 | Hide scores and stats | Sports score setting |
| 90 | Temporary reveal | Hold game or use Score hidden |
| 91 | Live, upcoming and completed games, replays | Sports schedule |
| 92 | Scores, stats, channels and watch actions | Side panel or phone game sheet |
| 93 | Polling, partial results and recovery | Sports page |

## Recordings

With the DVR on, every profile can open Recordings from Live TV or Saved.
The server checks which recordings the viewer can play, including channel
limits for kids. Recording and managing the DVR require both profile
permission and current server permission. Recording rules are visible only
to viewers who can record. Stopping, deleting or canceling also requires
permission for that recording or rule.

Continue watching appears whenever it has content, including recordings
in homes without movies or shows. Saved stays on the phone dock even
when a recording is the only item to resume and you open a page directly.
When there is no Suggestions tile,
finished-recording notices appear in Saved and Recordings. You can play
the recording or dismiss the notice in either place.

| # | Feature | Where to find it |
|---:|---|---|
| 94 | Status, retention, quota, scheduled and recorded lists | Live TV or Saved → Recordings, including /recordings. Quota appears for viewers who can record |
| 95 | Recording details, conflict, progress, play, stop and confirmed deletion | Recording row |
| 96 | Recurring rules, schedule problems and cancellation | Recordings → Recording rules |

## Watching

The small player shows connection problems and how to recover. Questions
such as “Are you still watching?” open over the page. Expanding keeps the
same playback session.
Choosing Play from the start opens the title at the beginning. During
Cast, the browser stays paused until the receiver disconnects.

| # | Feature | Where to find it |
|---:|---|---|
| 97 | Title loading, resume and recording prompt | On player entry before playback |
| 98 | Picture and tap | Tap to pause on demand. On live TV, click for channels or tap for controls. Space pauses |
| 99 | Back, title, playback badges and recording | Player header. During live TV, use Controls above the list or on the upright picture |
| 100 | On-screen actors and cast fallback | Below the player title when compatible |
| 101 | Live time bar, jump, start over and next program | Live controls and temporary channel label |
| 102 | Seeking, elapsed and remaining time, preview | On-demand time bar |
| 103 | Transport, channel and volume buttons | Bottom controls |
| 104 | Track and playback menus | Subtitles and Settings on control bar |
| 105 | Audio tracks and session choice | Player Settings → Audio |
| 106 | Subtitle tracks, timing and search | Player → Subtitles |
| 107 | Quality limit | Player Settings → Quality |
| 108 | Data use | Player Settings → Save data |
| 109 | Output device | Player Settings → Play on |
| 110 | Library versions and streamed copies | Player Settings → Source video |
| 111 | Engine choice | Player Settings → Playback engine |
| 112 | Cast, AirPlay, system picture in picture and fullscreen | Player controls when supported. The upright picture also has a Small player button |
| 113 | Find, download and restart with subtitles | Subtitles → Search for subtitles |
| 114 | Picture and text captions | Engine surface and browser player as supported |
| 115 | Segment skip, automatic skip and undo | Player prompts |
| 116 | Next episode, countdown and cancellation | Player end card |
| 117 | Stalling, alternatives, details and continuation | Player interruption notice |
| 118 | Startup, seeking, parked, sound, busy and error prompts | Player overlays and live channel Retry screen |
| 119 | Inactivity countdown and response | Still watching dialog |
| 120 | Shortcuts and media keys | Player. Select opens live channels, Up and Down browse, channel keys tune, Space pauses |
| 121 | Catch-up and trailers | Existing player links |

## Personal settings

| # | Feature | Where to find it |
|---:|---|---|
| 122 | Tab access, scrolling and admin fallback | Settings and Channels & guide link |
| 123 | Audio and subtitle language order and defaults | Playback |
| 124 | Subtitle appearance and sample | Playback → Subtitle look |
| 125 | Autoplay and automatic skip | Playback → While watching |
| 126 | Account and device quality and mobile data | Playback → Picture quality |
| 127 | Browser player option | Playback → Player |
| 128 | Start page and clock | Live TV & Home |
| 129 | Move, hide and reset rows | Live TV & Home → Home rows |
| 130 | TV shortcut, default guide category and saved first | Live TV & Home → TV guide |
| 131 | Category filtering, order and visibility | Live TV & Home → Guide categories |
| 132 | Channel search, saving and visibility | Live TV & Home → Channels |
| 133 | Swatches, keyboard selection and font license | Appearance, including both previous palettes |
| 134 | Identity, household, groups, sign-in and sign-out | Account |
| 135 | Password change | Account → Change password |
| 136 | Set, change or remove PIN | Account profile PIN controls |
| 137 | Device list, revocation and pairing | Account → Your devices |
| 138 | Profile limits, editing, kids restrictions, deletion and launch picker | Profiles |
| 139 | Versions, device, help and licenses | About |
| 140 | Diagnostic note, code and expiration | About → Send Log |
| 141 | Find, inspect, download and delete reports | About → Sent logs for admins |

## Administration

| # | Feature | Where to find it |
|---:|---|---|
| 142 | Server status, sign-in, encoder, storage and assistant budget | Server overview |
| 143 | Active sessions, refresh and stop | Watching now |
| 144 | Playback policy, conversion limits, defaults, reset and save | Playback limits |
| 145 | Score sources and leagues | Sports scores |
| 146 | Recorder policy, access, quotas, padding and retention | DVR |
| 147 | Download policy, quality, retention and access | Downloads. Offline video storage remains a native app function |
| 148 | Manage sources, refresh, history, user connections and removal | Sources |
| 149 | Group membership, access and defaults | Groups |
| 150 | User management, sign-in status and access changes | Users |
| 151 | Merge preview and confirmation, invite creation and revocation | Households |
| 152 | Agent access, creation and revocation | Agents |
| 153 | Channel filters, bulk changes, overrides, undo and paging | Channels & guide → Channels |
| 154 | Individual overrides, mappings, conflicts and preview | Channels → Edit |
| 155 | Source defaults, rules, groups and memberships | Channels & guide → Groups & rules |
| 156 | Guide feeds, matching, suggestions and program fixes | Channels & guide → Guide sources |
| 157 | Warnings, duplicates and refresh | Channels & guide → Health |
| 158 | Sign in again, validation and error states | Within the affected admin screen |
