# Streaming platform events

The events the connectors host publishes for activity on a streaming platform, and the shared-chat variants.

## Streaming platform events

The connectors publish what happens on a streaming platform as CloudEvents whose NATS subject is the
CloudEvents `type`. The platform is the `platform` attribute (`twitch`), not part of the subject, so a
workflow subscribes to `follow.received` once and narrows by platform only when it cares. The contract is
`shared/contracts/stream/openapi.yaml`; its payload schemas are the only description of each payload, so
read them there.

| Subject | Schema (envelope) | Payload |
|---------|-------------------|---------|
| `chat.message.posted` | `UserMessageEvent` | `UserMessage` |
| `bits.cheered`, `follow.received`, `raid.received`, `hype_train.started` | `Channel<Name>Event` | `ChannelCheer`, `ChannelFollow`, `ChannelRaid`, `ChannelHypeTrain` |
| `command.<slug>.invoked` | `ChatCommandEvent` | `ChatCommand` |
| `reward.redeemed` | `ChannelPointsRedeemEvent` | `ChannelPointsRedeem` |
| `stream.started`, `stream.ended` | `StreamOnlineEvent`, `StreamOfflineEvent` | `StreamOnline`, `StreamOffline` |
| `subscription.started`, `subscription.gifted`, `subscription.renewed`, `subscription.gift_upgraded`, `subscription.prime_upgraded`, `raid.cancelled`, `subscription.gift_forwarded`, `chat.announcement.posted`, `charity.donation.received`, `bits.badge_tier.reached`, `watch_streak.shared` | `Channel<Name>Event` | `Channel<Name>` |
| `shared.*` (see [Shared chat](#shared-chat)) | `ChannelShared<Name>Event` | the plain event's payload, except `Subscribe`, `SubscriptionGift` and `Raid`, whose shared payloads add the chat notification fields |
| `ad_break.scheduled`, `.started`, `.ended` | `ChannelAdBreak<Name>Event` | `ChannelAdBreak<Name>` (see [Twitch ad breaks](/services/connectors/twitch/channel-controls)); `end` is synthesized by the adapter, not sent by Twitch |

Rules the contract fixes:

- An event is closed: an unknown field, a missing or mistyped one, and a `null` where the schema has none
  are refused. A field the platform can lack (a gifter who is anonymous, a channel outside a shared chat)
  is required and nullable: it is present and `null`, never omitted, so a workflow condition reads `null`
  instead of failing on a missing key. Only `ChannelPointsRedeem.message`, `ChatterMembership.isFollower`
  and `ChatterMembership.subscriberTier` are omitted when absent; absent is never `false` or a default tier.
- `specversion` is `1.0.0`, what `BaseEvent` stamps on every TypeScript event; `sessionId` is present once the
  publisher knows a session; `workflowChain` is present only on a `chat.message.posted` the engine said itself.
- `command.<slug>.invoked` is one subject per command name, so its operation path is `/command.{slug}.invoked` and
  its `type` is a pattern, not a fixed value. Three publishers build it: the connectors when a viewer types the
  command, the api when the dashboard runs it, and the workflow engine's `command.run` step. `specversion` is
  optional on it because the engine does not stamp one, and `data.platform` is `null` on a run no chat caused,
  where `chatter` is empty too.

`TwitchEvents` (`shared/common/typescript/cloudevents/Twitch`) validates each event against its generated
validator before returning the bytes to publish, so an event that does not fit throws at the publish call
and nothing reaches the bus. Consumers do not validate again: the workflow engine matches on subjects and
reads `data` through expressions, and the api reads typed fields after the producer's check. Only
TypeScript consumes these events, so only TypeScript has generated code for them; a Go or Rust consumer that
decodes these payloads adds its language to the `x-consumers` of the operation. The shared fixtures in
`shared/contracts/stream/fixtures` run through the TypeScript validators and the contract document.

Every payload must also be a plain object. `TwitchEvents` throws when given a
class instance (anywhere in the payload), so a platform SDK event, whose data
sits behind getters and whose API client is an own property, can never be
serialized onto the bus by accident.

### Shared chat

During a Twitch shared chat session, activity in the other participants' channels also shows up in this broadcaster's chat. Twitch delivers it as a `shared_chat_*` chat notification with `source_broadcaster_user_id` set to the channel it happened in.

Those notices are published as separate `shared*` events, never as the plain event, so a partner's sub or raid does not fire this channel's alerts. Each carries the plain event's payload plus the chat notification fields, including `sourceBroadcasterId` and `sourceBroadcasterName`.

| Method | NATS Subject / Type | Twitch notice types |
|--------|---------------------|---------------------|
| `sharedSubscribe` | `shared.subscription.started` | `shared_chat_sub`, `shared_chat_sub_gift` |
| `sharedSubscriptionGift` | `shared.subscription.gifted` | `shared_chat_community_sub_gift` |
| `sharedRaid` | `shared.raid.received` | `shared_chat_raid` |
| `sharedResub` | `shared.subscription.renewed` | `shared_chat_resub` |
| `sharedGiftPaidUpgrade` | `shared.subscription.gift_upgraded` | `shared_chat_gift_paid_upgrade` |
| `sharedPrimePaidUpgrade` | `shared.subscription.prime_upgraded` | `shared_chat_prime_paid_upgrade` |
| `sharedPayItForward` | `shared.subscription.gift_forwarded` | `shared_chat_pay_it_forward` |
| `sharedAnnouncement` | `shared.chat.announcement.posted` | `shared_chat_announcement` |

A raid on this channel is published once, as `raid.received`, from Twitch's raid EventSub subscription. The matching `raid` chat notice is not published.
