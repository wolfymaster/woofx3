# Adding a platform integration

A streaming platform reaches the engine as a set of native subscriptions: the
platform's own event feeds, such as Twitch's EventSub `channel.follow` or
`channel.chat.notification`. A platform adapter in the
[connectors host](./index.md) turns each native notification into one or
more bus events (`follow.received`, `subscription.started`). Which native
subscription produces which event is recorded once, in the
[event rules](../../contracts/event-rules.md), and everything that depends on it is
derived from there: which subscriptions an engine holds itself, which events it
leaves to the PlatformProxy, and the tests that keep an adapter and the
catalog in step.

## How events reach an engine

An engine receives a platform's events over one of two transports
(`WOOFX3_TWITCH_TRANSPORT` for Twitch):

- **direct**: the engine holds every native subscription on its own
  connection to the platform and publishes every event its handlers build.
- **proxy**: the PlatformProxy holds the subscriptions a sleeping engine needs
  and delivers their events, stamped, over the engine socket. The awake
  engine holds every other native itself, on its own connection.

`proxySubscriptions()` names the event types a proxy may deliver. The proxy
relays a native only when every event it can produce is one of those: the
native is *pure*. `proxyNatives(platform)` lists them. For Twitch,
`channel.follow`, `channel.cheer`, `channel.raid`, channel point redemptions,
`stream.online`, `stream.offline`, `channel.subscribe`,
`channel.subscription.gift` and `channel.subscription.message` are pure.
`channel.chat.notification` is *mixed*: besides subs it carries
announcements, shared chat events, charity donations and more, so the proxy
never relays it.

Two rules follow, and the adapter applies both on the proxy transport:

1. **Which natives the engine holds.** The engine subscribes to every desired
   native that is not pure: a mixed native, or one that produces only events
   the proxy does not deliver (`channel.chat.message`,
   `channel.chat.notification`, `channel.hype_train.begin`,
   `channel.ad_break.begin`). Pure natives are left to the proxy.
2. **Which events the engine's own connection drops.** The proxy delivers an
   event type when it is in `proxySubscriptions()` and at least one of its
   sources is a pure native. The engine's own connection drops exactly those,
   so each event is published once. A sub notice in chat is a
   `subscription.started`, which the proxy delivers from `channel.subscribe`,
   so the engine drops it. A gift upgrade (`subscription.gift_upgraded`),
   Prime upgrade or pay-it-forward comes only from the chat notification, so
   no proxy ever has it and the engine publishes it, as it does announcements
   and shared chat events. A drop is logged at debug with its subject.

Both rules are decided per event type. Facts about a single event, such as
`simulated` or `exempt`, play no part in which connection carries it.

On the direct transport nothing is split and nothing is dropped.

An event type with no `sources` is produced by the engine itself on every
transport. The ad break heads-up (`ad_break.scheduled`) and the synthesized
`ad_break.ended` come from the adapter's own timers, not from a native
subscription.

## Adding a platform

1. **Declare the platform id.** Platform ids are the `platforms` of
   `shared/common/contracts/platform-gateway.json`; the event rules read them
   from there, so a `sources` key naming any other id fails generation.
2. **Name the sources.** In `shared/common/contracts/event-rules.json`, add the
   platform's native subscription types to the `sources` of every event they
   produce, under the platform id. For a platform with id `kick`, the
   `follow.received` entry would carry:

   ```json
   "sources": { "twitch": ["channel.follow"], "kick": ["channel.followed"] }
   ```

   Native type strings are the platform's own names and are not interpreted.
   Scopes, versions and subscription conditions stay in the adapter, keyed by
   native type. Raise `rulesVersion`, run `scripts/gen-contracts.sh`, and
   update the vectors, as for any [change to the rules](../../contracts/event-rules.md#changing-the-rules).
3. **Write the handlers.** The adapter keeps one handler per native type it
   subscribes to, and a desired list of those natives with whatever the
   platform needs to subscribe (the Twitch adapter's `SUBSCRIPTION_FACTORIES`
   and `TWITCH_DESIRED_SUBSCRIPTIONS` in
   `connectors/src/adapters/twitch/lib/twitchEventBus.ts`). Each handler builds
   bus events and publishes them through the adapter's publish function.
   A native notification that is one of the things a
   [rollup event](../../contracts/cloudevents/platform-events.md#rollup-events) stands for also publishes the rollup,
   once per occurrence, and is listed in that entry's `sources`. Without it, a streamer's any-platform triggers stay
   silent for the new platform.
4. **Split through the shared functions.** `directSubscriptions(desired,
   transport, platform, EVENT_RULES)` and `deliveredByProxy(platform, EVENT_RULES)` in
   `connectors/src/adapters/twitch/lib/transport/event-sources.ts` take the
   platform id and the rules and know nothing about Twitch. Both read
   `proxyNatives`, the same definition a proxy uses to choose what it relays. The first returns
   the desired natives the engine holds itself; the second is the predicate
   the engine's own connection drops events with, passed to publishing as
   `deliveredElsewhere`. `ProxyWithDirectTransport` runs the proxy and the
   engine's own connection side by side with one readiness.
5. **Assert coverage.** A test beside the adapter checks, against the
   generated catalog, that every native with a handler is a source of some
   event, and that every source the catalog names for the platform has a
   handler or is in a short, explained list of natives only the proxy holds
   (`connectors/src/adapters/twitch/lib/transport/event-sources.test.ts`). A
   source added to the catalog without a handler, or a handler for a native the
   catalog does not know, fails CI. `directSubscriptions` also refuses, at
   start, a desired native the rules name no event for.
