# Common utilities

Small packages shared by two or more services, kept in one place so the services cannot
drift apart on a rule.

| Package | Path | What it does | Used by |
| --- | --- | --- | --- |
| `conditions` | `shared/common/golang/conditions` | Names the operators a condition may use and the values each accepts. Workflow evaluates conditions and db-proxy checks the ones it stores, so a condition workflow would refuse is refused on save. | workflow, db-proxy |
| `http` | `shared/common/typescript/http` | `RequestGuard`: the Host and Origin checks (`WOOFX3_ALLOWED_HOSTS`, `WOOFX3_ALLOWED_ORIGINS`), and `secretsMatch`, a constant-time secret comparison. See [Host and Origin checks](../operations/deployment.md#host-and-origin-checks). | api, sceneManager |
| `integrations` | `shared/common/typescript/integrations` | The ids of account-backed integrations and the key of each one's enabled setting. See [Linked and enabled](../services/connectors/index.md#linked-and-enabled). | api, connectors |
| `templates` | `shared/common/typescript/templates` | Parses `{variable}` placeholders out of a command's argument pattern and extracts their values from a chat message, so validation on save and matching at run time agree. | api, connectors |
| `max-event-age` | `shared/common/typescript/max-event-age.ts` | Parses a trigger's `maxEventAge`: `never`, or the oldest an event may be on arrival. It accepts what `ParseMaxEventAge` in `workflow/internal/types/max_event_age.go` accepts. | api, sceneManager |

Tests sit beside each package (`*_test.go`, `*.test.ts`).
