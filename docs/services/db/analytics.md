# Analytics

::: warning Partly built
**Built:** step 1 — every platform event is written to `user_events` as it
enters the engine (see [The fact log](#the-fact-log)); step 3 — viewer,
follower and subscriber levels are sampled once a minute while live (see
[Gauge samples](#gauge-samples)); step 4 — per-session totals, per-viewer
totals, leaderboards and gauge series as engine RPCs (see [Reading the
log](#reading-the-log)); the engine side of step 5 — a `SESSION_SUMMARY`
webhook for every session that ends (see [Summaries to the
UI](#summaries-to-the-ui)); step 6 — each ended session compacted into
permanent tables and the raw detail pruned after a week (see
[Retention](#retention)).

**Not built:** the Convex table that stores summaries. This is
the design [stream
sessions](/services/db/stream-sessions#analytics-is-a-separate-subsystem) defers
to, written down so the first person to need a total does not invent a
different one.
:::

**Analytics answers questions about a broadcast that no single value can hold**
— how many bits this stream, who gifted the most subs, what the viewer count
did over the last two hours. It is the subsystem that turns the events the
engine already receives into numbers somebody can read.

It is deliberately *not* the counter resource. A counter is a register; this is
a fact table. The distinction is the whole design, so it comes first.

## Why counters are not the answer

A counter's value is one key in module storage at `state:<canonicalId>`
(`modules/woofx3/functions/counter.js:87`), holding `{ value, reached }`. That
shape is right for what a counter is for — a number workflows and chat commands
read and write, and that `goal.reached` fires on. It is wrong for analytics for
four separate reasons, none of which is fixable by trying harder.

**No time axis.** A register holds the current number. Nothing records what it
was an hour ago, so "subs over time" has no source to read. The only timestamps
a counter keeps are first-crossings in the `reached` map, one per configured
goal, and `counterReset` wipes even those (`counter.js:65-68`).

**No entity axis.** "Users who gifted five subs" needs a number *per viewer*.
Expressed in counters that is one key per viewer per metric — unbounded
cardinality in a key/value store with no query API. `ClearSessionScoped` and
its siblings already delete across the whole `module_storage` table
(`db/app/services/storage_service.go`, acceptable only because they are not
hot-path); a per-viewer key space is how that stops being true.

**Increments are destructive.** A counter cannot be recomputed. The stream
event fan-out is explicitly not gapless — core NATS, no JetStream, no replay
buffer (`shared/clients/typescript/api/stream-events.ts:10-14`) — so a dropped
event makes the number permanently and silently wrong, with nothing to
reconcile against. A fact log missing a row can be backfilled; a register that
missed an increment cannot be distinguished from one that did not.

**"This stream" and "forever" cannot both be safe.** A counter's `lifetime`
setting is `forever` or `session`, so holding both totals means two counters
incremented by the same workflow. There is no transaction spanning two keys —
`counter.js:11-15` says so explicitly, which is why a counter writes its value
and its `reached` record in a single `compareAndSet`. Two counters have no such
guarantee, so one failed write diverges them for good.

There is a fifth problem specific to `lifetime: session`, and it is the one
most likely to be mistaken for a bug. A session ends once the stream has stayed
down past the grace window (`DEFAULT_SESSION_GRACE_MS`, ten minutes,
`api/src/stream-session-policy.ts`) — never at `stream.ended`. So a
session-scoped counter clears shortly after a broadcast ends, counts offline
activity while the stream is down, and clears again when the next broadcast
begins. That is correct for ephemeral state, which is what the setting is for. It
is not what a tile reading "subs this stream" should do.

None of this argues for changing counters. It argues that totals are a
different subsystem, which is what this document is.

## Two shapes, not one

The queries Analytics is expected to answer divide cleanly, and conflating them
produces numbers that are quietly wrong rather than obviously missing.

**Counted events** accumulate from an append-only log. Bits, gift subs, subs
gained, raids, per-viewer totals. The payloads already carry what is needed:
`Cheer` has `userId` and `amount`, `SubscriptionGift` has `gifterId`, `amount`
and `tier` (`shared/common/typescript/cloudevents/Twitch/events.ts`).

**Observed levels** are gauges, and only sampling can produce them. Viewer
count and follower count are levels, not sums:

- Twitch emits no unfollow event, so follows cannot be netted into a follower
  count. A log of follows tells you gross arrivals, never the standing total.
- `stream.started` carries no viewer count at all — the payload comment says
  title, game and viewers all need a follow-up Helix lookup.

A design that only builds the event log will ship "followers over time" as a
running sum of follows, which drifts upward forever and never matches Twitch.

## What exists to build on

More than it looks like, which is why this is worth writing down before
someone starts from nothing.

| Piece | State | Where |
|---|---|---|
| Session partition key on every event | **Built** | `sessionId` CloudEvents extension, stamped centrally in `BaseEvent.ts` |
| Session records and segments | **Built** | `stream_sessions`, `stream_session_segments`; `StreamSessionService` |
| Every platform event reaching the engine | **Built** | `connectors/src/adapters/twitch/lib/twitchEventBus.ts`, 10 EventSub subscriptions |
| Fan-out including gift subs | **Built** | `api/src/stream-event-broadcaster.ts` |
| A per-viewer event table | **Built** | `user_events`, written by `UserEventRecorder` through `UserEventService` |
| Per-minute gauge samples | **Built** | `stream_gauge_samples`, written by `StreamGaugeSampler` through `StreamGaugeService` |
| A per-viewer rollup precedent | **Scaffolded, dead** | `treats` / `treats_summary` view; Twirp generated, no service mounted |

`treats_summary` is a **view** over `treats`, with `TotalPoints` and a
per-type distribution (`db/database/models/treat_summary.go:10-24`). Whatever
happens to treats, that is the shape a leaderboard wants, computed rather than
maintained.

Per-viewer values defined by a trigger and an aggregate rather than by a
table, such as a viewer's total bits or the streams they chatted in, are
[viewer facts](/services/db/viewer-facts). They are kept as they happen and read
one viewer at a time; this page's totals are read from the log.

### What was not stored

Until the fact log existed, follows, subs, cheers, raids and gift subs were
published to NATS and discarded. The only places an event from before then
survives are incidental:

- `workflow_executions.trigger_event` holds the originating CloudEvent verbatim
  (`db/database/models/workflow_execution.go:38-41`) — but only when a workflow
  fired, never for dashboard-triggered runs (`workflow/run_recorder.go:20-21`),
  and best-effort by design: "a failed write costs history, not correctness"
  (`run_recorder.go:36-39`).
- `alerts.payload` carries `{id, parameters, event}`, so the source event
  survives inside any alert that fired.

Both are biased samples — they contain the events that happened to trigger
something, and both are now pruned after the [retention](#retention) window.
Nothing is backfilled from them: Analytics is built around stream sessions,
and a session that ended before the log existed has nothing to count.

## The design

**The engine owns the facts. The UI owns the read model.**

The engine is the only process that can guarantee the record, because it is the
process receiving the events. Everything downstream of the fan-out is lossy by
construction, so a fact written anywhere else is a fact that can be missing
without anyone knowing.

1. **Persist each platform event** to `user_events`, adding `session_id` and an
   index on `createdat`. Write it where the event enters the engine, not where
   it is consumed, so a fact does not depend on a workflow existing.
2. **Sample the gauges.** One row per minute per session for viewer count, and
   the Helix follower and subscriber totals. The engine already polls stream
   status; this records what that poll currently throws away.
3. **Summarise per session.** On `session.ended`, roll the session's facts into
   a small set of totals and push them to the UI over the existing webhook
   channel.
4. **The UI stores summaries, not events.** One row per session per metric.
   That keeps Convex small, gives the dashboard reactive cross-stream history,
   and survives an engine reinstall — which raw facts on the streamer's own
   machine do not.
5. **Live "this stream so far" stays in memory**, as it is today. It is a
   display of the last few minutes, not a record, and giving it durability buys
   nothing.

Counters stay exactly as they are. If a goal bar wants "total bits this
stream", it should read a value *derived* from the log, so a missed event can
be repaired instead of being baked in.

### Do not buy a time-series database

A busy stream produces on the order of a thousand to ten thousand events.
Postgres and SQLite both handle that without noticing, and so does Convex with
an index. ClickHouse, Timescale and Prometheus solve a problem this system does
not have — and the engine cannot depend on a third-party service anyway
(`CLAUDE.md`), so the only admissible answer inside the engine is the database
it already runs.

### Let Twitch answer what Twitch knows

The UI already holds `bits:read`, `channel:read:subscriptions` and
`moderator:read:followers`, and calls none of the endpoints they unlock. Helix
gives the current follower total, the subscriber total and sub points, and its
own bits leaderboard — and will be *more* accurate than a local sum, because it
accounts for refunds, churn and expirations.

Use Helix for standing totals. Use the fact log for what Helix will not give:
attribution to a session, and the time axis.

## The fact log

`user_events` is the log, one row per event, never updated
(`db/database/migrate/migrations/*/0048_user_events_fact_log.go`).

| Column | Meaning |
|---|---|
| `event_id`, `source` | The CloudEvent identity. Unique together, so a redelivery is a conflict, not a second row. |
| `event_type`, `platform` | The CloudEvent `type` and `platform` extension, the streaming platform the event came from (`twitch`). Null for an event of a module that stamps none, which is normal: nothing requires a platform. The engine's own events are recorded under `woofx3`. |
| `module_id` | The manifest id of the module that registered the event's trigger. Null for rows written before the column existed and for an event no installed trigger declares. The module's name is not stored: the event feed resolves it from the installed module when it reads the log, so a rename shows on past events, and a module that has been uninstalled shows its id. |
| `platform_user_id`, `user_name` | The viewer, as the platform names them. Null when the event is attributable to nobody, and always null on an event with no platform, since a viewer is identified by platform and id. |
| `session_id` | The session the event was stamped with. Not a foreign key and not a stable key; resolve it. |
| `amount` | Bits, gifted subs, raiders or channel points, for the Twitch events the totals read. Null for every other event, and when the event carries no quantity. |
| `event_value` | The CloudEvent `data`, whole. |
| `occurred_at` | The CloudEvent `time`. The time axis every reader groups on. |

**One writer, on the bus.** `UserEventRecorder` (`api/src/user-event-recorder.ts`)
subscribes to the event types it records (below) and calls `UserEventService.RecordUserEvent`.
It sits in the api rather than in each platform integration because the api
already holds the db-proxy client and one subscriber serves every platform; it
is on the ingestion path in the sense that matters — nothing has to react to an
event for it to be recorded. A failed write is retried a few times, which is
safe only because the write is idempotent.

**What is recorded.** The event types the streamer selected, plus the
analytics types, which are recorded whatever the selection so a recap never
depends on it. There is no rate measuring and no manifest flag: a type is
either logged or not, and the streamer decides.

- **Offered** (`EventLogSettings.offered`): the event catalog
  (`api/src/event-catalog.ts`), every subject an installed `eventbus` trigger
  fires, so installing a module offers its events. It leaves out what the event
  rules' `logWithheld` names, chat
  (`chat.message.posted`: it fires at chat rate, no total is built from it, and it
  has its own channel) and the `shared.*` events (they happened in another
  channel during shared chat), and wildcard trigger patterns
  (`command.*.invoked`), which name a family of subjects rather than one event.
  The catalog re-reads the triggers on every trigger registration or
  deregistration on the bus, every five minutes as a safety net, and with
  backoff until its first read succeeds.
- **On by default** (`defaults`): offered types with a trigger whose taxonomy
  has an `alert.*` entry, the set the Alerts menu offers, except `alert.chat`,
  `alert.shared` and anything under them (`isDefaultAlertTaxonomy`).
- **The selection** (`EventLogSelection`): one per engine, stored in the
  engine's settings under `eventLog.selection` as overrides on the defaults,
  `{ shown, hidden }`, keyed by event type. `enabled` is
  `(defaults ∪ shown) − hidden` within `offered`. Overrides naming a type no
  installed module offers are kept, so reinstalling the module restores the
  choice, and a newly installed module's alert-worthy types are on without
  anyone re-selecting. Read and written with `getEventLogSettings` and
  `setEventLogSelection`; a type turned on is recorded from the moment the
  call resolves, never retroactively.
- **Analytics types**: the event rules' `metric` types, which the totals
  read, recorded even when no installed trigger offers them.

`EventLogSelectionSource` (`api/src/event-log-selection.ts`) recomputes the
settings whenever the catalog or the selection changes, and the recorder
rebinds its subjects to `enabled ∪ analytics types`. A simulated event (the
envelope's `simulated` stamp, inferred for an engine that does not stamp; see
[CloudEvents](../../contracts/cloudevents/index.md#envelope-extensions)) is skipped.

`listEvents` reads the log back a page at a time, so a dashboard feed merges
history and live events by CloudEvent id. A page is not counted
(`ListRecentUserEvents` with `skip_total`), and the history reaches back as far
as the [retention](#retention) window.

**Live push.** `StreamEventBroadcaster` pushes each `subscribeStreamEvents`
client exactly the types it asked for, within `offered`; a client that names
no types gets the fixed set older clients relied on (follow, subscribe, gift,
cheer, raid, stream online/offline, the three ad-break events). A session
holds one registration, so a client re-registers when what it wants changes
and the new types replace the old. The bus subscriptions are the union of
every client's types, bound and unbound as that union changes. Chat is never
pushed.

**Attribution.** An event type the event rules give an `actor` (cheer,
follow, raid, redemption, sub, gift, resub, the gift-paid, prime-paid and
pay-it-forward upgrades, and moderation actions) names its viewer, and its
quantity where the rules give an `amount`, as the rules say
([Event rules](../../contracts/event-rules.md)). Every other event is attributed
through its trigger's `emits` [identity annotations](../../contracts/module-manifest/triggers.md#identity-fields),
read by the rules' `emitsActor`: the one `string` field marked
`identity: "viewer"`, its `displayName`, and `anonymousWhen`. A trigger that
marks none, marks several, or disagrees with another trigger of the same
subject attributes its events to nobody. Such events carry no `amount`.
`charity.donation.received` is monetization but its unit is money, which
`metric` leaves out, so it is not counted.

**The totals read only the types they name.** Every aggregate filters by
`event_type`, so the wider log changes no total, leaderboard or session
timeline.

**Anonymous events count, but not for anybody.** An anonymous cheer or gift is
stored with a null viewer, so channel totals include it and no per-viewer total
can credit it to someone — including the account Twitch uses to stand in for
anonymous gifters.

**A gift arrives twice.** Twitch sends a community gift as one
`SubscriptionGift` for the gifter and one gifted `Subscribe` per recipient, and
both are recorded as sent. "Subs gained" counts one or the other, never both.

**Idempotency covers our retries, not Twitch's.** The CloudEvent id is minted
when the event is published, so it dedupes the recorder retrying a write. A
Twitch redelivery arrives with a new CloudEvent id; Twurple drops those by
EventSub message id within one process, which does not survive a restart.

## Gauge samples

`stream_gauge_samples` holds one row per sampled minute of a live segment
(`db/database/migrate/migrations/*/0050_stream_gauge_samples.go`).

| Column | Meaning |
|---|---|
| `segment_id` | The segment the sample was taken in. The stable key: a session's samples are the samples of the segments it owns now. |
| `session_id` | The session that owned the segment when the sample was recorded. Informational, like the stamp on `user_events`. |
| `sampled_at` | The minute the sample stands for, truncated to the minute in UTC. Unique within a segment. |
| `viewer_count` | `GET /helix/streams`. |
| `follower_total` | `GET /helix/channels/followers`, `total`. |
| `subscriber_total`, `subscriber_points` | `GET /helix/subscriptions`, `total` and `points`. |

**A missing row is a minute nobody sampled, never zero.** Each metric is null
on its own when its Helix read failed, and a row with every metric null is
refused, so "we looked and could not tell" never reads as "there were none".

**Sampled in the engine, not by a module.** `StreamGaugeSampler`
(`api/src/stream-gauge-sampler.ts`) ticks five seconds into every minute. It
calls Helix with the broadcaster's token and writes a system table, neither of
which module code may do ([engine integrity](../../contracts/engine-integrity.md)), so
it is not a module background task the way `timer_expiry` is. It sits in the
api next to `getStreamStatus` and the session resolver, which already hold the
token setting and open and close segments.

**Only while live.** A tick does nothing unless a segment is open, so an
offline session gets no rows rather than a flat line of zeroes, and
`RecordStreamGaugeSample` itself refuses a sample when no segment is open or
the sample predates the open one. A tick also skips the minute when Helix
says the stream is not live, which it does for a minute or two after
`stream.started` arrives: those minutes are left unsampled rather than guessed.

**A 429 is waited out, not dropped.** A rate-limited read is retried after
Twitch's `Ratelimit-Reset`, or with doubling waits when it names none, for up
to 45 seconds into the minute. A metric still limited after that is left null
in that minute's row, with a warning; the others are recorded.

## Reading the log

Five engine RPCs read the log and the samples
(`api/src/routes/analytics.ts`), backed by `UserEventService`'s
`GetStreamSessionEventTotals`, `GetViewerEventTotals`,
`ListViewerLeaderboard` and `ListStreamSessionUserEvents` and by
`StreamGaugeService.ListStreamGaugeSamples`:

| RPC | Answers |
|---|---|
| `getStreamSessionTotals(sessionId)` | Bits, cheers, subs, gifted subs, follows, raids and raiders for a session, plus peak and average viewers from its samples. |
| `getViewerTotals({ platform, platformUserId, sessionId? })` | Bits, cheers, subs gifted and gifts for one viewer, in a session or over their lifetime. |
| `getLeaderboard({ metric, sessionId?, minTotal?, limit? })` | Top cheerers (`bits`) or gifters (`giftedSubs`), keeping viewers at or above `minTotal`. |
| `getStreamSessionGauges(sessionId)` | Every sampled minute of a session, oldest first. |
| `getStreamSessionEvents({ sessionId, limit? })` | The events the session totals count, oldest first, as `cheer`, `follow`, `sub`, `giftedSubs` or `raid` with the viewer's name and amount, for placing them on a timeline. At most `limit` (1-1000, default 500), with `total` saying how many there are in all. |

Each returns `null` for a session that does not exist.

A session that has ended and been [compacted](#retention) is read from its
compact rows rather than the raw log, and a lifetime figure adds the compact
rows of every compacted session to the raw rows no compaction covers. The
answers are the same either way, before or after the raw rows are pruned.

**A session owns a span of time, and its events are the ones in it.** A session
runs from its start until the session that replaced it began, or to now while
it is open. A split closes one session and opens the next at the same instant,
so sessions tile time and every event lands in exactly one. The reads resolve
the session to that window once, from the session record, and select events by
`occurred_at` — a range scan on the index the fact log already has. The stamped
`session_id` is not read at all.

That is the "resolve once, not per row" the stamp requires, and it was chosen
over a materialised canonical column because there is nothing to keep in step:
a split or merge changes the session's bounds and the next read follows. It
also counts events that were published unstamped (before the first
`session.started` reached a process). Offline events between broadcasts belong
to the idle session that owns that time, so they count toward lifetime figures
and no stream's recap. Any future
operation that moves time between sessions must keep their bounds describing
the time each one owns.

The gauge reads resolve through segments instead, because samples are only
ever taken inside one and carry its id.

**What counts as what.**

- *Subs* are subscriptions viewers pay for themselves: new subs not paid for
  by a gift, resubs shared in chat, and upgrades from Prime or from a gift.
  They are the `sessionTotal` types with the unit `subs` and no `amount`, so
  the event rules alone decide what counts. *Gifted subs* are counted from the
  gifter's side, the gift's `amount`. The gifted `Subscribe` rows are left out
  of subs, so the two add up without counting a gift twice. Which rows the
  totals read is the event rules' `sessionTotal` types, and a row is left out
  when its kind entry names a `metricUnless` path that holds true in its
  payload (`isGift` on `subscription.started`; see
  [Event rules](../../contracts/event-rules.md)). The extraction is spelled per
  dialect and runs only on rows of those types inside the window. The rules
  are compiled in, so an engine rolled back to a build with other rules reads
  the same stored rows by its own rules; no row is rewritten.
- *Free trials* are left out of subs unless the streamer counts them; see
  [Free trials](#free-trials).
- *Peak* and *average viewers* use the minutes that have a viewer count; an
  unsampled minute or a failed read is left out, not counted as zero. Both are
  `null` when no minute was sampled.
- *Session events* are the rows the totals count and nothing else: a gift is
  its gifter's `SubscriptionGift` alone, never its recipients' gifted subs,
  so the list and the totals agree on what happened.
- *Lifetime* is every event recorded, regardless of session, so merges and
  splits cannot change it, and neither does pruning: a pruned event is still
  counted from its session's compact rows.

**Anonymous events count for the channel and for nobody.** They carry no
`platform_user_id`, so they are in session totals and never in a viewer's
totals or on a leaderboard. A viewer is `(platform, platform_user_id)`; the
name shown is the one on their most recent named event of any type, because
names change; two names at the same instant resolve to the one that sorts
first.

### Free trials

A sub or resub whose payload has `isFreeTrial: true` is the start of a trial
nobody has paid for. It is published, alerted on and logged like any other, but
it is not in *subs*, the session events or a viewer's compacted `subs` unless
the engine setting `analytics.countFreeTrials` is `true`. It is off by default;
`getAnalyticsSettings` and `setAnalyticsSettings` read and write it.

The setting is part of the query rather than of what is recorded, so changing it
changes the current session's totals at once, from the session's start. A
session that was already [compacted](#retention) keeps the figures it was
compacted with.

Over the PlatformProxy a renewal never says it is a trial: Twitch's
`channel.subscription.message` has no such field. The chat notice an engine reads
itself does.

## Summaries to the UI

When a session ends, `SessionSummaryEmitter` (`api/src/session-summary-emitter.ts`)
reads it back and sends one `SESSION_SUMMARY` webhook
(`EngineEventType.SESSION_SUMMARY`, `"session.summary"`) over the same
channel as every other engine callback. It subscribes to `session.ended` on
the bus like any other consumer; the resolver does not call it, so a slow read
cannot hold up the next session being adopted.

The payload is `SessionSummaryEvent` in `shared/clients/typescript/api/webhooks.ts`:

```ts
interface SessionSummaryEvent {
  type: "session.summary";
  sessionId: string;          // the stable key; equals session.id
  schemaVersion: number;      // SESSION_SUMMARY_SCHEMA_VERSION, currently 1
  generatedAt: string;        // ISO 8601; when the engine computed this snapshot
  session: StreamSession;     // closed, with its segments oldest first
  totals: SessionSummaryTotals;
}

// StreamSessionTotals without its sessionId.
type SessionSummaryTotals = {
  bits: number;
  cheers: number;
  subs: number;               // self-paid new subs, resubs, upgrades; excludes gifted
  giftedSubs: number;         // counted from the gifter's side
  follows: number;
  raids: number;
  raiders: number;
  peakViewers: number | null; // null when no minute was sampled
  averageViewers: number | null;
  viewerSampleMinutes: number;
};

interface StreamSession {
  id: string;
  status: "open" | "closed";  // always "closed" in a summary sent on session.ended
  startedAt: string;          // ISO 8601
  endedAt: string | null;     // ISO 8601; set in a summary sent on session.ended
  segments: { id: string; startedAt: string; endedAt: string | null }[];
}
```

`session` and `totals` are exactly what `getStreamSession(sessionId)` and
`getStreamSessionTotals(sessionId)` return at the moment of sending — the
emitter calls the same functions — so every figure means what [What counts as
what](#reading-the-log) says it means.

**Summaries only.** Nothing in the payload names a viewer. This is the copy of
a stream's history that leaves the streamer's machine for a multi-tenant
store, which is the reason the [PII constraint](#two-constraints-to-design-against)
gives for sending summaries at all. Leaderboards and per-viewer totals stay in
the engine, read over RPC while the engine has them.

**Every delivery is a whole snapshot, and repeats are expected.** A receiver
stores the summary keyed on `sessionId`, replaces a stored one whose
`generatedAt` is older, and ignores one whose `generatedAt` is newer. That
makes a redelivery harmless and lets the engine re-summarise a session whose
bounds moved — a merge, or a late correction — by sending it again:
`SessionSummaryEmitter.summarise(sessionId)` is safe to call for any session at
any time. A receiver that sees a `schemaVersion` it does not know should keep
the row but not interpret fields it does not understand.

**When it arrives.** A session ends on a split, at the next `stream.started`
past the grace window, so a summary can arrive hours or days after the
stream it describes, and a broadcast that ends with a short dropout is never
summarised until the next real one begins. The session currently open has no
summary; "this stream so far" is a live read, not a stored one.

**A session that was never live** still ends and is still summarised: no
segments, every count zero, `peakViewers` and `averageViewers` null,
`viewerSampleMinutes` zero. That is a real answer, not a missing one.

**Compacted first.** Before it reads the totals, the emitter asks db-proxy to
[compact](#retention) the session (`UserEventService.CompactStreamSession`),
so the session's copy is made while the raw log still holds all of it, and a
re-summarised session has its copy rebuilt from the log as it stands. A
failed compaction is logged and the summary sent anyway, from the raw log;
db-proxy's cleaner compacts the session later.

**What can be missed.** The webhook is best-effort, like every engine
callback: a UI that is not registered or not reachable when the session ends
does not get that summary, and nothing retries it. Sessions ended before the
UI started storing summaries have none either. Both are recoverable from the
engine while its database lasts — `listStreamSessions` plus
`getStreamSessionTotals` yield the same two halves the webhook carries, for
every session, because a session's totals are kept in its compact rows after
its raw events are pruned.

## Retention

Recording the streamer's selected event types makes the raw log grow with every
module, and nobody drills into one alert from last week. Stream recaps,
though, must last forever. So the engine keeps two kinds of data: the detail
of what happened, for a week, and what a recap needs, for good.

### Kept forever

- **Session summaries**, in Convex (above).
- **Per-viewer totals per stream**: `viewer_session_totals`, one row per
  viewer with any event in the session — bits, cheers, subs gifted, gifts,
  subs, and the newest name the session saw with when it saw it.
- **Each stream's timeline**: `session_timeline_events`, exactly the events
  `getStreamSessionEvents` lists (cheers, follows, subs, gifts from the
  gifter's side, raids), with everything the log holds about them but their
  payload.
- **Gauge samples** (the recap's viewer chart) and
  [viewer facts](/services/db/viewer-facts).

Both compact tables stay on the engine: they name viewers.

### Compaction

`UserEventService.CompactStreamSession(stream_session_id)` copies one closed
session out of the raw log, selecting events by the session's window like
every other read, never by the stamped session id. It deletes the session's
previous copy and writes the new one in one transaction, so it is idempotent,
and it records the compaction in `stream_session_compactions` with the window
it covers and when it ran. The open session cannot be compacted: it still
owns the present.

It runs:

- **when a session ends**, from `SessionSummaryEmitter`, before the summary
  is read (see [Summaries to the UI](#summaries-to-the-ui)), and again
  whenever a session is re-summarised;
- **from db-proxy's cleanup worker**, once when it starts and then every
  hour before it prunes anything, for each closed session whose copy is
  missing or out of date: never compacted (the backfill for sessions that
  ended before compaction existed, or while the api could not reach
  db-proxy), compacted with bounds the session no longer has, or holding a
  raw event recorded after its compaction (a write retried across the
  session's end). The backfill runs here rather than in a migration because
  it is the same compaction the api asks for, kept in one place, and the
  cleaner has to find sessions left behind anyway.

The reads take a closed session from its copy when the copy's window is still
the session's; the open session and any session not yet compacted read the
raw log. Lifetime figures add every copy to the raw events no compaction
covers. Compaction windows never overlap, because closed sessions' bounds do
not move; any future operation that moves them must compact the sessions it
touches while their raw events are still there.

### Pruning

db-proxy's `CleanupWorker`, which already prunes the outbox and the viewer
facts' dedupe rows, deletes detail older than `EVENT_DETAIL_RETENTION_PERIOD`
(default `168h`, 7 days) every `OUTBOX_CLEANUP_INTERVAL` (default an hour),
in batches of `EVENT_DETAIL_PRUNE_BATCH_SIZE` rows (default 1000). These and
the other worker settings must be positive, durations written like `168h` or
`30s`; db-proxy refuses to start on a value that is not, naming it.


| What | Deleted when | Never deleted |
|---|---|---|
| `user_events` | It occurred before the window and a compaction made after it was recorded covers the time it occurred in. | A row in the open session's time, in a closed session not yet compacted, before the first session began, or recorded after its session was compacted. |
| `alerts` | It settled (`completed`, `failed`, `timed_out`, `skipped`, `replayed`) and was created before the window. | A row still `sent`, `dispatched` or `playing`. |
| `workflow_executions` and their `workflow_execution_steps` | The run settled (`completed`, `failed`, `cancelled`) before the window. | A pending or running run. |

A session ends at the next `stream.started`, so a session can stay open well
past a week; its raw events wait for it to end and be compacted.

Once the cleaner deletes a session's first raw event, it marks the
compaction pruned (`pruned_at`), in the same transaction. From then on the
copy is the only record of the session and is never rebuilt:
`CompactStreamSession` refuses it with `failed_precondition`, and a raw event
recorded into its time afterwards is kept but not counted.

The engine does not prune the UI's copies in Convex (`engineAlerts`, the run
history); the UI repository owns their retention.

## Two constraints to design against

**The stamped session id is not a stable key.** Splits move segments between
sessions retroactively, so a reader aggregating events must not group on the
stamp — see [Splits are
retroactive](/services/db/stream-sessions#splits-are-retroactive-and-events-are-immutable).
The reads above resolve the session to its time window once per query instead.

**Per-viewer rows are personal data.** A leaderboard of who spent what is the
first thing this system will hold that a viewer could reasonably ask to have
deleted. Retention and deletion are a design input here, not an operational
afterthought, and they are the reason step 5 sends summaries rather than
shipping every viewer's activity to a multi-tenant store. The raw detail is
[pruned](#retention) after a week; the per-viewer totals of each stream are
kept, on the engine only.

## Gaps that block specific questions

| Question | Blocked by |
|---|---|
| Gifts in the UI's live feed | The UI drops `SubscriptionGift`: no `PlatformEventType` for it (`client/src/lib/platforms/engine-events.ts:5-8`, woofx3-ui). The engine already broadcasts it, and "users who gifted N subs" is answered from the log by `getLeaderboard`. |

The dashboard's "recent" figures read the log too, by time rather than by
session: `UserEventService.ListRecentUserEvents` returns the latest events at
or after a given instant and how many there were. `getDashboard().recentActivity`
is the latest twenty of the last 24 hours, and `getDashboardStats().recentEvents`
is the count for the same span (`api/src/routes/dashboard.ts`). Both count only
the event rules' `metric` types (`ANALYTICS_EVENT_TYPES` in
`api/src/user-event-recorder.ts`), not every
trigger's events. Both are empty or zero on a quiet day, which is the true
answer. `getDashboardStats` has no
account count: the engine is single-tenant and has nothing to count.

## Build order

Each step is independently useful and safe to stop after:

1. **Write the facts** — done. `user_events` carries the session and the
   time axis, and every platform event is written as it arrives. Nothing reads
   it yet; the corpus accumulates from the day it landed.
2. **Expose sessions** — done. `listStreamSessions` / `getStreamSession` on
   the engine surface return sessions with their segments, so the UI can
   enumerate past streams and see when each was actually live.
3. **Sample the gauges** — done. Viewer count per minute, Helix totals on the
   same tick, stored per segment in `stream_gauge_samples`.
4. **Query the log** — done. Per-session totals, per-viewer totals,
   leaderboards and gauge series as engine RPCs, resolving each session to
   its time window once per query.
5. **Summarise to the UI** — the engine half is done: a `SESSION_SUMMARY`
   webhook on `session.ended`, one whole snapshot per session. The Convex
   table behind it lives in the UI repository.
6. **Keep the recaps, drop the detail** — done. Each ended session is
   compacted into permanent tables, and the raw log, alerts and run history
   are pruned after a week (see [Retention](#retention)).

There is no backfill from alerts or run history. Analytics are per session:
a month is the sessions that started in those thirty days, summed from their
summaries, so it needs nothing stored beyond them.

Step 1 came first because it is the only one that cannot be added
retroactively: a day without it is a day of history that does not exist.
