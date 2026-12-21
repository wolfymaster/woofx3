# Twitch API commands

The command envelope used for imperative Twitch API calls, and the commands it carries.

## Twitch API Commands

`TwitchApi` events use a command envelope rather than a CloudEvent. All commands publish to the platform gateway's `platform.gateway.api.execute` NATS subject, which names the platform in the body; the connectors Twitch adapter reads the bare envelope and a CloudEvent carrying it as `data` alike. The reply is one `platform.gateway.api.execute.result` CloudEvent (see [Twitch channel controls](../../services/connectors/twitch/channel-controls.md#the-same-commands-on-the-platform-gateway)).

```typescript
// shared/common/typescript/cloudevents/Twitch/commands.ts
// subject: "platform.gateway.api.execute"
// payload: { platform: "twitch"; command: string; args: Record<string, unknown> }
```

### Commands

| Method | Command string | Description |
|--------|----------------|-------------|
| `timeout` | `timeout` | Time out a user in chat |
| `updateStream` | `updateStream` | Change the title, category or tags |
| `createMarker` | `createMarker` | Place a stream marker (live only) |

```typescript
interface TimeoutArgs {
  userId?: string;          // or userName
  userName?: string;
  durationSeconds: number;  // 1 to 1209600
  reason?: string;          // at most 500 characters
}

interface UpdateStreamArgs {
  title?: string;           // at most 140 characters (not UTF-16 units)
  category?: string;        // free text, resolved through Twitch's category search
  categoryId?: string;      // used as given; "" clears the category
  tags?: string[];          // at most 10, each at most 25 letters or numbers
}

interface CreateMarkerArgs {
  description?: string;     // at most 140 characters
}
```

The connectors Twitch adapter serves more commands than these helpers build; the full list, the replies and the rules it checks are in [Twitch channel controls](../../services/connectors/twitch/channel-controls.md).

### Usage

```typescript
const [subject, payload] = factory.TwitchApi().timeout({ userName: 'bad_actor', durationSeconds: 600 });
nats.publish(subject, payload);
```
