# Renamed events

Every event name follows one grammar (see [Event names](./cloudevents.md#event-names)). An engine that advertises `events.canonicalNames` publishes the names in the right-hand column; an older engine publishes the left-hand ones. A workflow, alert or module written against an old name keeps working while the engine accepts both spellings.

This page is generated from the rename data in `shared/common/contracts/event-rules.json` by `.github/scripts/renamed-events.mts`, and it is deleted together with that data once the engine stops accepting the old names.

## Events and commands

| Old name | Name |
|---|---|
| `user.message` | `chat.message.posted` |
| `channel.follow` | `follow.received` |
| `channel.cheer` | `bits.cheered` |
| `channel.subscribe` | `subscription.started` |
| `channel.subscriptionGift` | `subscription.gifted` |
| `channel.resub` | `subscription.renewed` |
| `channel.giftPaidUpgrade` | `subscription.gift_upgraded` |
| `channel.primePaidUpgrade` | `subscription.prime_upgraded` |
| `channel.payItForward` | `subscription.gift_forwarded` |
| `channel.raid` | `raid.received` |
| `channel.unraid` | `raid.cancelled` |
| `channel.hypetrain` | `hype_train.started` |
| `channelpoints.redeem` | `reward.redeemed` |
| `channel.announcement` | `chat.announcement.posted` |
| `channel.charityDonation` | `charity.donation.received` |
| `channel.bitsBadgeTier` | `bits.badge_tier.reached` |
| `channel.watchStreak` | `watch_streak.shared` |
| `channel.sharedSubscribe` | `shared.subscription.started` |
| `channel.sharedSubscriptionGift` | `shared.subscription.gifted` |
| `channel.sharedRaid` | `shared.raid.received` |
| `channel.sharedResub` | `shared.subscription.renewed` |
| `channel.sharedGiftPaidUpgrade` | `shared.subscription.gift_upgraded` |
| `channel.sharedPrimePaidUpgrade` | `shared.subscription.prime_upgraded` |
| `channel.sharedPayItForward` | `shared.subscription.gift_forwarded` |
| `channel.sharedAnnouncement` | `shared.chat.announcement.posted` |
| `channel.ad_break.upcoming` | `ad_break.scheduled` |
| `channel.ad_break.begin` | `ad_break.started` |
| `channel.ad_break.end` | `ad_break.ended` |
| `stream.online` | `stream.started` |
| `stream.offline` | `stream.ended` |
| `stream.status.requested` | `connectors.stream_status.refresh` |
| `queue.next` | `queue.advanced` |
| `workflow.health.snapshot` | `workflow.health.reported` |
| `module.change.add` | `module.installed` |
| `module.change.update` | `module.updated` |
| `module.change.delete` | `module.deleted` |
| `module.change.state` | `module.state.changed` |
| `command.created` | `db.command.created` |
| `command.updated` | `db.command.updated` |
| `command.deleted` | `db.command.deleted` |
| `kofi.donation` | `kofi.donation.received` |
| `kofi.subscription` | `kofi.subscription.paid` |
| `kofi.shop_order` | `kofi.order.placed` |
| `kofi.commission` | `kofi.commission.ordered` |
| `fourthwall.donation` | `fourthwall.donation.received` |
| `buymeacoffee.donation` | `buymeacoffee.donation.received` |
| `giveaways.winner` | `giveaways.winner.drawn` |
| `HEARTBEAT` | `service.heartbeat.reported` |
| `workflow.execute` | `workflow.run.start` |
| `workflow.cancel` | `workflow.run.cancel` |
| `workflow.replay` | `workflow.run.replay` |
| `action.execute` | `workflow.action.execute` |
| `engine.scene.command` | `engine.scene.apply` |
| `engine.obs.command` | `engine.obs.execute` |
| `engine.obs.options` | `engine.obs_options.get` |
| `engine.obs.status` | `engine.obs_status.get` |
| `engine.obs.browser_source.refresh` | `engine.browser_source.refresh` |
| `engine.companion.module.request` | `engine.companion_module.request` |
| `engine.companion.dashboard_credential` | `engine.companion_credential.get` |
| `engine.companion.relay_config.set` | `engine.relay_config.set` |
| `platform.gateway.capabilities` | `platform.capabilities.get` |
| `platform.gateway.field_options` | `platform.field_options.get` |
| `barkloader.module.field_options` | `barkloader.field_options.get` |
| `ui.notify.alert` | `engine.alert.enqueue` |
| `widget.queue.skip` | `engine.widget_queue.skip` |
| `widget.queue.clear` | `engine.widget_queue.clear` |
| `widget.queue.replay` | `engine.widget_queue.replay` |

## Families with a variable segment

| Old name | Name |
|---|---|
| `chat.command.{slug}` | `command.{slug}.invoked` |
| `db.<entity>.<operation>.system` | `db.<entity_snake>.<operation>` |

In an outbox name the dots of a multi-word entity become underscores and the scope segment is dropped: `db.module.trigger.registered.system` is now `db.module_trigger.registered`.

Every name under the retired prefixes `channel`, `channelpoints`, `user`, `chat.command` has been renamed.
