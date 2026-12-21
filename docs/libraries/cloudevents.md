# CloudEvents client library

The shared TypeScript client builds every event described in the [CloudEvents contract](../contracts/cloudevents/index.md): `EventFactory` for typed events and the encoding helpers for the wire.

## EventFactory

`EventFactory` is the entry point for creating events. Instantiate it once per service, passing the service's identifier as `source`.

```typescript
// shared/clients/typescript/cloudevents/EventFactory.ts
import EventFactory from '@woofx3/cloudevents';

const factory = new EventFactory({ source: 'my-service' });

// Twitch channel events
const twitch = factory.Twitch();

// Twitch API command events
const twitchApi = factory.TwitchApi();

```

### Publishing an event

Each factory method returns an `EventTuple` — a `[subject, payload]` pair ready to publish directly on the NATS client:

```typescript
const nats = // ... your NATS connection
const [subject, payload] = factory.Twitch().chatMessage({
    messageId: 'abc-1',
    channelId: '123',
    channelName: 'wolfymaster',
    chatterId: '456',
    chatterName: 'Viewer1',
    chatterLogin: 'viewer1',
    message: 'hello world',
    amount: 0,
    isPaid: false,
    membership: { isBroadcaster: false, isModerator: false, isSubscriber: false, isVip: false },
    fromEngine: false,
});

nats.publish(subject, payload);
```

---

## Utility Functions

```typescript
// shared/clients/typescript/cloudevents/utils.ts

// Encode a CloudEvent to Uint8Array for NATS publish
function encode(event: any): Uint8Array

// Encode a command envelope to Uint8Array for NATS publish
function encodeCommand(payload: { command: string; args: Record<string, unknown> }): Uint8Array
```

Both functions serialize to JSON and encode as UTF-8 bytes. These are used internally by the event factories but can be used directly if you need to build custom envelopes.
