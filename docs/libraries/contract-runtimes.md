# Contract runtimes

Packages that implement a contract in code. Each is generated from the contract's
source, except the small hand-written runtime beside the generated part.

| Package | Language | Contract | Generated from |
| --- | --- | --- | --- |
| `eventrules` | Go (`shared/common/golang/eventrules`), TypeScript (`shared/common/contracts/eventrules`), Rust (`shared/common/rust/eventrules`) | [Event rules](../contracts/event-rules.md) | `shared/common/contracts/event-rules.json` |
| `platformgateway` | Go (`shared/common/golang/platformgateway`); TypeScript is `@woofx3/api/platform-gateway` | [Platform gateway](../contracts/platform-gateway.md) | `shared/common/contracts/platform-gateway.json` |
| `messages` | Go (`shared/common/golang/messages`); TypeScript and Rust beside the CloudEvents libraries | [Message contracts](../contracts/cloudevents/message-contracts.md) | `shared/contracts/<name>/openapi.yaml` |

`scripts/gen-contracts.sh` regenerates the event rules and platform gateway code; the
message contract generators are described in
[Message contracts](../contracts/cloudevents/message-contracts.md#generating).
`--check` fails when a generated file differs from what is committed, in CI too.

Each runtime runs the same conformance vectors (`shared/common/contracts/testdata`), so a
case one language fails fails CI. The services that use them are api, barkloader,
connectors, db-proxy, sceneManager and workflow for event rules, and connectors, api and
workflow for the platform gateway.

## Using the event rules

```go
facts, err := eventrules.Classify(eventrules.StaticCatalog(), eventrules.Envelope{Type: "bits.cheered", Source: "twitch", Platform: "twitch"})
if err == nil && eventrules.Metric(facts) { /* count it */ }
```

The same call in TypeScript and Rust is in [Event rules](../contracts/event-rules.md#example).
