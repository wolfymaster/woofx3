# Chat command dispatcher

How the connectors host reads every platform's chat lines and runs the commands they name. The chat-command API the UI uses is in [Chat commands and groups](../../api/chat-commands.md).

`connectors/src/chat/` holds the platform-neutral chat command dispatcher: it
reads every platform's chat lines, runs the commands they name, and replies
through the [platform gateway](../../../contracts/platform-gateway.md) to the platform each
line came from. The host runs it (`connectors/src/host/chat-service.ts`) in a
bus scope of its own that holds `CHAT_DISPATCHER_GRANTS` and nothing more. It
starts once the platform gateway answers, because its replies go through the
gateway, and before the first link settings are read. If the first command
listing fails, the host does not start. No other
service runs chat commands, and the dispatcher announces `command.<slug>.invoked` with the event `source`
`connectors`.

Each `chat.message.posted` goes through these steps in order:

1. **Trust.** A line the engine said itself (`fromEngine: true`, see
   [Own lines on the chat feed](./../twitch/adapter.md#own-lines-on-the-chat-feed)) is dropped. A
   line with no known `platform` attribute or no speaker id is refused. A
   line is trusted only when its CloudEvent `source` is its platform
   adapter's (`twitch` for Twitch), and a trusted line with no speaker login
   is refused. An untrusted line, such as one the api's event simulator
   published, runs public commands only. Its badges count as unknown, so it
   writes no groups. A line said
   in a partner channel during a shared chat session never counts as the
   broadcaster or a moderator, and writes no groups either.
2. **Groups.** A trusted line from the channel itself updates the built-in
   derived groups (subscriber, vip, moderator, broadcaster, the tiers,
   follower), writing only what changed since that viewer's last line.
3. **Match.** `!name rest` names a command, in any case: `!DISCORD` runs
   `discord`. Built-in commands win over a
   stored command with the same name, and a built-in can be limited to some
   platforms.
4. **Authorise.** A public command runs for anyone. Any other command
   needs a trusted line: an untrusted line's login and badges are whatever
   its publisher wrote, so it is refused without a lookup, as built-in
   commands refuse it. On a trusted line, a command that allows roles runs
   for a speaker the platform reported in one, and anyone else needs a grant
   on `command/<name>`, looked up by the line's login. A refused speaker is
   told so.
5. **Cooldown.** The cooldown is per command. A line inside it is dropped
   completely and is not announced.
6. **Handler.** The invocation is announced on `command.<slug>.invoked`
   (source `connectors`, `platform` set to the line's platform), and then the
   command runs: a stored command runs its workflow or its actions.

A non-empty reply is a `chat.send` to the `origin` target. For a trusted line
it is threaded under that line. Its idempotency key is
`dispatcher:<line id>:<command name>`, where the line id is the platform's id
for the message, or the CloudEvent id for an untrusted line, and it is
`requestedBy` `dispatcher`. A reply longer than 500 characters is cut.
Nothing is retried; an undelivered reply is logged.

**Who a viewer is.** In-memory state is keyed by the platform and that
platform's user id, never by a display name. The memory of written groups
is keyed this way, and the permission cache by that and the login, so two
accounts that show the same name never share a decision.
Permission and group rows in db-proxy are keyed by the speaker's login,
lowercased: db-proxy keys permission and group rows by login.

**Stored commands** are read from db-proxy, the owner of the data.
`db.command.created`, `db.command.updated` and `db.command.deleted` only trigger a
reload, and the snapshot they carry is never applied. Reloads wait
`WOOFX3_CONNECTORS_DISPATCHER_RELOAD_DEBOUNCE_MS` for more events. Then one
listing is read and applied by command id, so a renamed command stops
answering to its old name. Reloads run one at a time, in order. A failed
reload keeps the last good table, and a backstop reloads every
`WOOFX3_CONNECTORS_DISPATCHER_RELOAD_BACKSTOP_MS` even with no event. A
command's cooldown keeps running when the command is reloaded. Starting the
dispatcher fails if its first listing fails.

**Built-in commands** (`connectors/src/chat/builtins.ts`) are handed to the
dispatcher as its `builtins`. Each runs only for a line from the platform
itself: a simulated line is ignored and logged.

| Command | Platforms | Who | What it does |
|---|---|---|---|
| `!grantcommands <login>` | all | a grant on the command | Gives the login the moderator role on every command. |
| `!revokecommands <login>` | all | a grant on the command | Takes it back. |
| `!vanish` | Twitch | a grant on the command | Times the speaker out for 1 to 600 seconds. A broadcaster or moderator is spared. |
| `!permit <login>` | all | broadcaster, moderator, or a grant | Lets the login post links past chat moderation's links rule for that rule's permit time. Answers that links are not filtered when the rule is off; a permit for oneself is ignored. Permits are in memory and end with a restart. |
| `!title <text>` | Twitch | broadcaster, moderator, or a grant | Sets the stream title. |
| `!category <name>` | Twitch | broadcaster, moderator, or a grant | Sets the stream category. |
| `!marker [text]` | Twitch | broadcaster, moderator, or a grant | Places a stream marker and says its position. |

The login of a grant command must match `^[a-z0-9_]{1,25}$` after the `@` is
dropped and case is folded; anything else gets a usage line and changes
nothing. The Twitch commands call the Twitch adapter on the platform gateway's
`api.execute` subject and wait `WOOFX3_CONNECTORS_DISPATCHER_TWITCH_API_TIMEOUT_MS`. A
failure becomes a chat line: no answer in time is reported as unknown (Twitch
may still apply the change), a Twitch adapter that is off or not linked says
so, and any other refusal gives Twitch's reason. `CHAT_DISPATCHER_GRANTS`
includes `platform.gateway.api.execute` among its requests.
