# Event rules conformance vectors

Plain JSON cases every event rules runtime must pass, whatever language or
repository it lives in. Each file names the `rulesVersion` it was written for;
a runtime generated from another version must not run them.

- `classify.json`: `cases` give an envelope (and optional `entries` added to
  the static catalog) and the facts `classify` returns, or the error it
  refuses with. `triggers` give `kindFromTrigger` lookups; `catalogs` give
  entries `Catalog.with` accepts or refuses.
- `policies.json`: `cases` give an envelope, `nowMs` and an optional
  `maxAgeMs`, and every policy's answer, the retention and `isFresh` for it.
  `proxySubscriptions` is the list `proxySubscriptions()` returns, in order, and
  `staticTypes` the list `staticTypes(policy)` returns for every policy.
- `declare.json`: `declare` cases give `mayDeclare` verdicts, `publish` cases
  `mayPublish` verdicts, `patterns` the answers of `isPattern`, and `emits`
  the `marked` flag and actor paths `emitsActor` reads from a trigger's emits,
  or the error it refuses with.
- `legacy.json`: `cases` give an envelope and the `origin` and `simulated`
  `fromLegacy` reads or infers for it; `errors` give envelopes it refuses.
- `renames.json`: `canonicalName`, `legacyName`, `canonicalPattern` and
  `busName` (in both eras) answers for names, families and patterns, and
  `guards`: `mayDeclare` and `mayPublish` verdicts (the refusal code only) for
  legacy and canonical spellings. The TypeScript, Go and Rust runtimes run it.

## Running them

In this repository each runtime has one table test that loads every file:

```bash
cd shared/common/golang/eventrules && go test ./...
cd shared/common/rust/eventrules && cargo test
cd api && bun test tests/event-rules-contract.test.ts
```

## Copying them

Another repository copies this directory at the `rulesVersion` its generated
code was built from, together with that code, and runs the same table test
against its copy. The files import nothing and refer to nothing outside this
directory. When the rules change, bump `rulesVersion`, regenerate, update the
vectors, and copy both again.
