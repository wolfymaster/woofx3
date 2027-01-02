# Browser pairing

A web app that talks to a local or self-hosted engine directly needs its own client id and secret, and no secret may be baked into a bundle anyone can download. Pairing gives each browser its own credentials, approved by a person who is already using the engine. The flow is the device-code shape of RFC 8628: the browser shows a code, and the operator types it somewhere trusted.

A program outside a browser, such as a command line tool, gets an API key by the same flow: see [Device login](#device-login).

Browser pairing exists only on an engine whose deployment sets `WOOFX3_HOSTING` to `local` or `self`. Such an engine advertises the `clients.pairing` capability, and its gateway's `ping()` answers `{ status: "ok", pairing: "available" }`. A managed engine, or one with `WOOFX3_HOSTING` unset, leaves `pairing` out of `ping()` and answers a browser's `startPairing` and `cancelPairing` with `not_available` (its `claimPairing` answers `not_found`, as no such pairing can exist). The types and helpers are in `@woofx3/api/pairing` (`shared/clients/typescript/api/pairing.ts`); the engine side is `PairingRegistry` in `api/src/pairing.ts`.

## The flow

1. **The browser starts.** It makes a verifier with `newPairingVerifier()` (32 random bytes, base64url) and keeps it in memory only. It calls `startPairing({ description, verifierHash })` on the unauthenticated gateway, where `verifierHash` is `pairingVerifierHash(verifier)` (PKCE's S256). The engine takes the origin from the request's `Origin` header, never from a parameter, and answers with a pairing id, a user code, an expiry and a poll interval.
2. **The browser shows the code**, formatted `ABCD-EFGH` with `formatPairingCode`, and polls `claimPairing({ pairingId, verifier })`.
3. **The operator approves.** On a surface that is already a client of the engine (the desktop window, or a browser paired earlier), they type the code. `lookupPairing({ userCode })` returns the pairing with the origin and description to show them; they check the origin and call `decidePairing({ pairingId, decision: "approve" })`, or `"deny"`.
4. **The browser collects its credentials.** Its next `claimPairing` creates the client (`kind = paired`, bound to the origin) through db-proxy and answers `{ status: "approved", credentials }`. The credentials are given once: the pairing is gone after that.

`claimPairing` answers:

| Status | Meaning |
|---|---|
| `pending` | Not decided yet. Poll again after the interval. |
| `slow_down` | Polled too soon. Wait the returned `pollIntervalMs`, which grows by 5 seconds each time. |
| `approved` | Here are the credentials. |
| `denied` | The operator refused, or withdrew the approval, or the client that approved was revoked. |
| `expired` | Nothing was decided, or claimed, before the pairing expired. Start a new one. |
| `not_found` | No such pairing for this browser: also the answer to a wrong verifier or origin. |
| `failed` | The engine could not create the client. Retry when `retryable`. |

The browser can give up with `cancelPairing({ pairingId, verifier })`. An approver can list every pairing waiting for a decision or a claim with `listPendingPairings()`.

An approval can be taken back until it is claimed. `decidePairing` with `"deny"` withdraws it, from any approver, and deleting or revoking the client that gave it withdraws every approval of that client nobody has claimed. Otherwise a leaked key could approve a login, be revoked, and still collect a new key. A claim that is already creating its client finishes, and the client it made is listed like any other.

The user code is a correlation id, not a credential. Approving needs a client of the engine, and collecting the credentials needs the verifier, which never leaves the browser. A code read off a stream or a screenshot lets nobody in. The engine logs each started pairing at info level, with its origin, description and user code, so an operator without a screen can match a code to its browser. The `client.pairing.started` event says that a browser or device is waiting, with its `kind`, its origin or scopes, its description and its expiry, but never its code: the operator reads the code off the browser or device itself. A browser's goes to every client. A device's goes only to clients with a live [event stream](./engine-callbacks.md) subscription, never to a callback URL or an events target: whoever starts a device login is anonymous and may reach a managed engine, and must not be able to make it call out.

## Which origins may pair

- The request must carry an `Origin`. A call without one is not from a browser; a program asks for a [device login](#device-login) instead.
- `null` is refused: opaque origins cannot be told apart.
- A page served from `localhost`, `127.0.0.1` or `[::1]` (over http or https) names the browser's own machine, not the engine's. On the desktop engine (`WOOFX3_HOSTING=local`), which listens on loopback alone, the two are the same machine, so such a page may pair unlisted. On any other engine it must be listed like any other origin.
- Any other page may pair only over https, and only once the operator has listed its origin in `WOOFX3_ALLOWED_ORIGINS`. With no list set, the engine refuses every such origin, and the refusal names the setting. A hosted web app therefore cannot pair with an engine unless that engine's operator chose to let it.
- Plain http from another computer is refused even when listed: it would carry the secret across the network in clear.
- The desktop app's own window (`tauri://localhost`, `tauri.localhost`) is refused: the desktop shell registers with the registration token instead.

The request guard runs first, so only origins it admits reach `startPairing` at all. Unset, `WOOFX3_ALLOWED_ORIGINS` defaults to the loopback origins and the desktop app's window (plus any dashboard `WOOFX3_UI_URL` names), so the hosted web app cannot reach a desktop engine. Those defaults are not a list the operator named: they let a browser reach the engine, but only the loopback rule above lets one pair. Pairing never admits more than the request guard does.

A paired client stays bound to its origin. `authenticate` refuses its credentials from any other origin, or from a request with no `Origin`, with the same refusal as wrong credentials. That stops the secret being used from another web page, because a browser always sends the page's real `Origin`. It is not a defence against a stolen secret: any client outside a browser, on any machine that can reach the engine, can send the paired origin. Treat a paired secret like any other client secret, and delete the client if it is exposed.

The claim must come from the origin that started the pairing. Calls naming a pairing from any other origin answer `not_found` and change nothing, so another web page that learns a pairing id cannot end that pairing. A client outside a browser can send the pairing's origin, so one that reads a pairing id from the log or the event can end the pairing with three wrong verifiers; the browser then starts a new one.

## Device login

A program that runs outside a browser logs in with the steps above and these differences. An engine offers it whatever its `WOOFX3_HOSTING`, and advertises the `clients.deviceLogin` capability. `GET /health` lists the capabilities (`capabilities.enabled`), so a program without credentials can check before it starts.

1. **The program starts.** It calls `startPairing({ kind: "device", description, verifierHash, scopes })`. `scopes` lists the [scopes](./api-keys.md#scopes) it asks for: at least one, all known to the engine, or the start is refused with `invalid_request`. The request must carry no `Origin`. One that has an `Origin` comes from a web page, which must use browser pairing, and is refused with `origin_refused`.
2. **The program shows the code** and polls `claimPairing`, as a browser does.
3. **The operator approves.** `lookupPairing` and `listPendingPairings` return the pairing with `kind: "device"` and its `scopes`, in place of a browser's `origin`. Show the scopes to the operator before they decide. They approve all of them or none.
4. **The program collects its key.** Its next `claimPairing` creates an [API key](./api-keys.md) with those scopes, named after the description, and answers `{ status: "approved", kind: "device", apiKey }`. The key is given once.

An API key cannot approve scopes it does not have, just as it cannot create a key with them: `decidePairing` answers `{ ok: false, code: "scope_not_held", missingScopes }`. The pairing stays pending, so that approver may still deny it, and a client that has the scopes may approve it. A client that is not an API key may approve any scopes.

Only a request with no `Origin` can claim or cancel a device login. A web page that learned the pairing id and even the verifier gets `not_found` and changes nothing.

Anyone who can reach the engine can start a device login, and its description says whatever the program chose. The code is what ties a login to the program in front of the operator, so an approver should ask for the code rather than offer a waiting login to approve with one click.

## Limits

Each limit bounds what an unauthenticated caller can make the engine hold or do. They are `DEFAULT_PAIRING_CONFIG` in `api/src/pairing-config.ts`.

| Limit | Value | Why |
|---|---|---|
| Expiry | 10 minutes | Long enough to walk to another machine. |
| Poll interval | 5 seconds | RFC 8628's default. |
| Pairings waiting at once | 5 | Browsers and devices together. The bound on memory and on approver noise. |
| Pairings waiting from one origin | 2 | So one origin cannot fill every slot. |
| Device logins waiting at once | 3 | Devices have no origin to tell them apart, so they share this. It leaves browsers at least 2 of the 5 slots. |
| Starts per origin | 6 a minute | A sliding window. |
| Device login starts | 6 a minute | Shared by every device, and below the limit for one peer address, so devices behind a reverse proxy cannot use up the starts of browsers that come through it. |
| Starts from browsers and devices together | 20 a minute | A non-browser caller can forge `Origin`. |
| Starts from one peer address | 10 a minute | Whatever `Origin` the caller sends. The address is the one the engine's server sees, never `X-Forwarded-For`: behind a reverse proxy, the engine's own edge included, every caller shares the proxy's address, and the limit then applies to all of them together. |
| Wrong claims before a pairing ends | 3 | A wrong verifier on `claimPairing` or `cancelPairing` from the pairing's own origin (from any request with no `Origin`, for a device login). |
| Denials remembered | 20 | So a denied browser learns it was denied; the oldest is forgotten first, and its browser then sees `not_found`. |

A refused start says why (`rate_limited` with `retryAfterMs`, or `too_many_pending`), and the engine logs each refusal. Denying a pairing frees its slot at once, so an operator can clear a flood of unwanted requests without waiting for them to expire.

**A stranger who can reach an engine can stop every device login on it for as long as they keep trying**, and denying does not help. All devices share the 6 starts a minute, and a start counts even when it is cancelled, so a caller that starts and cancels its own logins uses them all up while leaving nothing to deny. The engine's log shows it: a `Pairing started` and a `Pairing cancelled by its requester` line each time. Not counting cancelled starts would not fix this. Behind a reverse proxy, a managed engine's included, every caller shares one address and so its limit, and without either limit an anonymous caller could make the engine log and announce logins without end. The same caller can also just hold the 3 waiting slots, and take each again as it is denied or expires. The way around it is to create an [API key](./api-keys.md) in a client that is already signed in, such as the dashboard, and give the program that key: neither step uses these limits.

## Where pairings live

Pending pairings live in the api's memory, like Twitch device logins. A pairing is a request waiting a few minutes for a person, not a record: the client it may become is created through db-proxy, which owns clients, only when the browser or device claims it. Keeping pairings out of the database means a verifier hash and an unapproved request never reach disk, and nothing needs cleaning up. An api restart forgets every pending pairing; the browser, which is polling, sees `not_found` and starts again. Expiry is checked whenever a pairing is touched, and the limits bound how many there can be, so no timer runs.

The client row is created at claim time, not at approval. The pairing is marked as being claimed in the same turn as the check, so two claims at once cannot create two clients. If db-proxy fails, the pairing goes back to approved and the claim answers `failed` with a generic message (the detail goes to the engine's log); the next poll retries. An approval that is never claimed expires without creating anything. If the credentials are created but the answer never reaches the browser, the client exists but was never used; it can be deleted like any other client.

## Running a self-hosted engine with pairing

- Set `WOOFX3_HOSTING=self`.
- Set `WOOFX3_ALLOWED_ORIGINS` to the origins of the web app that will pair, and `WOOFX3_ALLOWED_HOSTS` to the engine's own host names. Without the origin list, no browser can pair with a self-hosted engine: a `localhost` page names the browser's machine, so it has to be listed too.
- Serve the engine and the web app over https, unless both are on the same machine.
- Every paired browser can approve the next one; there are no roles. An [API key](./api-keys.md) can approve one only with the scope `clients:admin`.

### Approving the first browser

The first browser needs an approver that is already a client. On the desktop engine that is the desktop window. A self-hosted engine may have no such client yet, and the engine has no command of its own for approving from the server. Until it does, approve with a short script that registers its own client with the engine's registration token, then decides the pairing by the code the browser shows:

```ts
import type { Woofx3EngineApi } from "@woofx3/api";
import type { ApiGatewayContract } from "@woofx3/api/rpc";
import { newWebSocketRpcSession } from "capnweb";

const gateway = newWebSocketRpcSession<ApiGatewayContract>("ws://127.0.0.1:5050/api");
const { clientId, clientSecret } = await gateway.registerClient("pairing approver", {
  registrationToken: (await Bun.file("/app/data/secrets/registration-token").text()).trim(),
});
const api = gateway.authenticate(clientId, clientSecret) as unknown as Woofx3EngineApi;

const found = await api.lookupPairing({ userCode: process.argv[2] });
if (!found.ok) {
  throw new Error(`no pairing for that code: ${found.code}`);
}
console.log(`${found.pairing.description} at ${found.pairing.origin}`);
// Check the origin is the web app you expect before approving.
console.log(await api.decidePairing({ pairingId: found.pairing.pairingId, decision: "approve" }));
```

A self-hosted engine keeps that token in a file unless you set one yourself; see [The self-hosted token file](../../operations/deployment.md#the-self-hosted-token-file) for where it is, how to add another tool with it and how to replace it. The path in the script is the production image's.

Run it on the engine's host, with the code the browser shows (`bun approve.ts ABCD-EFGH`). The registered client stays; delete it afterwards with `deleteClient` if you no longer need it.
