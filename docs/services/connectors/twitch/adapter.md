# The Twitch adapter

What the `twitch` adapter in the [connectors host](../index.md) serves and publishes, how chat leaves the engine, and how its own lines reach the chat feed. The streamer-facing API is in [Twitch channel controls](./channel-controls.md).

`connectors/src/adapters/twitch/` holds the engine's Twitch integration:
EventSub turned into bus events, and the Twitch API commands answered through
Helix (see [Twitch channel controls](./channel-controls.md)). `adapter.ts` wraps
it for the host:

- **When it runs.** While Twitch is linked and enabled (`desired` is
  `connected && enabled`). Unlinking or disabling stops it, and linking or
  enabling starts it, with no restart.
- **Start.** Each start builds a fresh `TwitchApplication` from the adapter's
  scoped bus, the host's db-proxy client and the Twitch settings. It listens
  for `setting.integration.token.updated` (a relink while running swaps the
  token in place), then connects. A start that finds no token stored after all
  rejects, so the adapter goes `degraded` and is retried. When the host aborts
  a start, the connect gives up at its next step (reading the token, looking
  up the broadcaster, or waiting for EventSub to confirm) and closes whatever
  it had built.
- **Unlink.** An unlink clears the token and publishes the same
  `setting.integration.token.updated` as a relink. The running adapter ignores
  an update that leaves no token stored (debug log) and keeps its connection
  until the host reads the link as disconnected and stops it.
- **Token renewal.** Who renews the stored token depends on where it came
  from (`selectStrategy` and `publicClientIdOf` in
  `shared/clients/typescript/twitch/token-strategy.ts` decide, for every
  service alike):

  | Token from | Renewed by | How the adapter gets a new one |
  |---|---|---|
  | A dashboard's Twitch app | The dashboard, which keeps the refresh token and app secret | Asks the api service on `platform.gateway.token.get` |
  | The engine's public Twitch app (a device login) | The api service alone, since its refresh tokens are single-use | Asks the api service on `platform.gateway.token.get` |
  | The engine's confidential app (`WOOFX3_TWITCH_CLIENT_ID` and `_SECRET`) | Each service holding the token, with the app's credentials | Refreshes it and writes it back to `twitch_token`, unless a relink replaced the stored token meanwhile |

  A renewal that fails (Twitch refuses the refresh, or the api service is
  unreachable or refuses) is logged and reported as a fault, reason
  `Twitch token renewal failed (<provider>): <error>`: the adapter goes
  `degraded`, its restart reads the stored token afresh, and repeated failures
  park it until Twitch is relinked or re-enabled. The reason shows under the
  adapter's status in `/health`. A failure from a connection already closed
  (by stop or a relink) is ignored.
- **Stop.** Aborts a connect or relink still in progress, stops the ad
  heads-up scheduler, disconnects EventSub, closes the Twitch client, and
  waits for event publishes still in flight, all within the host's stop
  deadline. Nothing from a stopped run survives into the next start, so
  enable, disable and re-enable cycles leave one EventSub connection. A
  publish the bus refuses, or an event that does not fit its contract, is
  logged with its subject and dropped. The host
  then closes the adapter's subscriptions.
- **Manifest.** Publishes every Twitch event subject
  (`@woofx3/common/cloudevents/Twitch/events`), subscribes to
  `setting.integration.token.updated`, requests `platform.gateway.token.get` and
  `engine.shoutout.enqueue` from the api, and serves `platform.gateway.api.execute`
  with a 9_000 ms budget (`TWITCHAPI_SERVED_BUDGET_MS`): below the 10_000 ms the
  api, the sandbox's `ctx.twitch` and the chat dispatcher's built-in commands wait,
  and above a Helix call's own 8_000 ms deadline. A served `helix` call gets
  the smaller of that deadline and the time left in the budget.
- **While it is down**, the host answers every `platform.gateway.api.execute` request as `ok: false` coded `not_linked` when no account is linked, else
  `integration_unavailable` (turned off, still connecting, or parked). The api
  reports the second as `unavailable`.
- **`/health` detail.** `broadcasterId` and `eventSub`
  `{established, expected, ready}`: how many EventSub subscriptions Twitch has
  confirmed. A subscription Twitch refused delivers no events at all, so a
  shortfall here is worth investigating even while the adapter is `connected`.

### Chat egress

The Twitch adapter performs the [platform gateway](../../../contracts/platform-gateway.md)'s
chat and moderation actions (`egress.ts`), each as one Helix call made as the broadcaster
through the same `helix` path the dashboard uses:

| Action | Helix call | Delivered when |
|---|---|---|
| `chat.send` | Send Chat Message, with `reply_parent_message_id` from `replyToMessageId` | Twitch posts the line; the outcome carries its `messageId`. A line Twitch did not post (AutoMod, a blocked term, a chat mode) is `dropped` with Twitch's reason. |
| `chat.announce` | Send Chat Announcement | Twitch answers 2xx (it sends 204). `options.twitch` is `{ color? }`, one of `primary`, `blue`, `green`, `orange` or `purple`; `primary` when absent. Any other key or colour fails the request for Twitch as `invalid`. |
| `chat.pin` | Pin Chat Message for `{ messageId }`; Send Chat Message then Pin Chat Message for `{ message, durationSeconds? }`, with `durationSeconds` as `duration` | Twitch pins the line. A line posted but not pinned is `failed` with the message "posted but not pinned: ..." and still carries its `messageId`, so a caller can pin it again instead of posting it twice. |
| `chat.delete` | Delete Chat Messages with `message_id` (scope `moderator:manage:chat_messages`) | Twitch removes the line (204). A blank id is refused before the call, since Twitch clears the whole chat without one. A line Twitch will not delete, older than 6 hours, already gone (404) or the broadcaster's or another moderator's (400), is `invalid`. |
| `moderation.warn` | Warn Chat User with `user_id` and `reason` (scope `moderator:manage:warnings`) | Twitch records the warning, which the viewer must acknowledge before chatting again. A 409 (another change to the viewer's warning state raced it) is tried once more, then `upstream`. A reason over 500 characters is `invalid` before the call. A link without the scope gets 401, so `forbidden`. |
| `moderation.timeout` | Ban User with `user_id` and `duration` (scope `moderator:manage:banned_users`) | Twitch times the viewer out. 1 second to 2 weeks; a reason up to 500 characters. |
| `moderation.ban` | Ban User with `user_id` and no `duration` | Twitch bans the viewer. |

The moderation actions refuse the broadcaster as `invalid` without a call:
the adapter acts with the broadcaster's own token, and no rule may punish the
channel's owner. Only the adapter knows its broadcaster's id, so this check is
here rather than in the gateway.

Every line goes through `guardChatLine`: a line that starts with the command
prefix (`!`, from `connectors/src/chat/command-prefix.ts`) gets a zero-width
space in front, so the engine's own line, which comes back on the chat feed as
the broadcaster's, never runs a command. The `helix` chat
operations get the same guard, since both paths build the request in one place.

Twitch's error statuses map to failure codes in one table:

| Helix status | Failure code |
|---|---|
| 400, 422 | `invalid` |
| 401, 403 | `forbidden` |
| 429 | `rate_limited` |
| anything else | `upstream` |

A call that gets no answer is `unconfirmed` if the request had left for
Twitch (Twitch may have acted, so it is never resent), else `failed`/`upstream`
"did not reach Twitch before the deadline". Each call gets the smaller of
Helix's 8 s deadline and the time left in the gateway's budget.

All gateway chat writes wait their turn in one send queue, which runs them one at a time
in arrival order, so gateway lines reach chat in the order they were sent. The queue
lives as long as the adapter, so its order holds across a restart. A write
still waiting when its request's deadline passes is dropped without being
sent. Once `WOOFX3_TWITCH_SEND_QUEUE_CAP` writes are waiting, the next is
`failed`/`rate_limited` at once. Nothing is retried, a 429 included. A write
whose turn comes while the adapter is stopped or reconnecting after a relink
is `unavailable` with `stopped` or `starting`.

### Own lines on the chat feed

The engine speaks with the broadcaster's token, so every line it says comes
back on EventSub's chat feed as the broadcaster's. The adapter tells those
lines apart from the streamer typing and marks them on the `chat.message.posted`
event (`lib/self-sent.ts`):

- Every Send Chat Message call is recorded just before the request leaves,
  whether it comes from the platform gateway's `send` or its `api.execute`
  `helix` command, along with the gateway request's `workflowChain` when
  there is one. Twitch's answer settles the record: a posted line is kept
  under its message id, and a refused or dropped line is forgotten. A call
  with no answer keeps the record, because Twitch may have posted the line.
- A chat message is the engine's when its id matches a recorded line. An echo
  that arrives before Twitch has answered the send matches by its text
  instead, ignoring whitespace and the guard's zero-width space, and only
  when the broadcaster sent it. A command the engine said behind the guard is
  not matched by an echo that starts with a bare `!`, since that is the
  streamer running the command. Each record answers for one echo only, so the
  streamer typing the same words afterwards is still the streamer.
- A matched message is published with `fromEngine: true`, and its CloudEvent
  carries the sending run's `workflowChain`, which is how the workflow loop
  guard sees a workflow answering its own line. Every other message has
  `fromEngine: false` and no chain. Lines sent through the `api.execute`
  `helix` command are marked `fromEngine` but never carry a chain.

Records expire after `WOOFX3_TWITCH_SELF_SENT_TTL_MS`, and at most
`WOOFX3_TWITCH_SELF_SENT_CAPACITY` are held, the oldest forgotten first. They
live as long as the adapter, so a line said just before a restart is still
known when it echoes after it; `/health` shows how many are waiting as
`ownLinesAwaitingEcho`. Announcements are not recorded: Twitch hands them
back as chat notifications, not chat messages.

connectors pins its `@twurple/*` packages to the release
`shared/clients/typescript/twitch` resolves. TypeScript only treats the two
copies' classes as one type when name and version match, so upgrade both
lockfiles together.
