# Docs site

These docs are published at `https://docs.woofx3.tv/engine/`. The UI repository
publishes the streamer guide and the developer docs at the same host, and one
router sends each path to the right site.

## How it is served

- `.github/workflows/docs.yml` builds `docs/` with VitePress (`base` is
  `/engine/`) and deploys it with `wrangler deploy` as the Worker
  `woofx3-docs-engine`. `docs/wrangler.toml` holds its settings: the built
  files are its static assets, and it has no route and no `workers.dev` address.
- The docs router (`docs-router/` in woofx3-maintenance) owns `docs.woofx3.tv`.
  It calls this Worker through a service binding, with `/engine` removed from
  the path, so the Worker's name must match the binding in that repository.
- A push to `master` that touches `docs/` deploys. Pull requests only build the
  site (`docs-checks.yml`) and never see the credentials.
- After a deploy the workflow fetches `https://docs.woofx3.tv/engine/` and fails
  if it does not answer 200. Assets can take a moment to reach every edge, so it
  retries first.

## Settings

The deploy job runs in the GitHub environment `docs`, which only accepts the
`master` branch:

| Name | Kind | Value |
|---|---|---|
| `CLOUDFLARE_API_TOKEN` | secret | A Cloudflare token with Workers Scripts: Edit on the account |
| `CLOUDFLARE_ACCOUNT_ID` | variable | The Cloudflare account id |

Cloudflare cannot limit a token to a single Worker, so the branch restriction on
the environment is what keeps the token from other code. The workflow's first
step names whichever of the two is missing.

## First deploy

The router refuses to deploy while a Worker it binds to does not exist. Deploy
in this order:

1. Run this workflow by hand (Actions, docs deploy, Run workflow) with
   `skip_smoke` ticked, since the host does not answer yet. Do the same for the
   guide site in the UI repository.
2. Deploy the router in woofx3-maintenance.
3. Run this workflow again without `skip_smoke` to confirm the live site.

Before step 2 the Cloudflare zone also needs a route with no Worker for
`docs.woofx3.tv`, so the edge router does not answer for the host.
