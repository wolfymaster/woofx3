# Command and action execution subjects

The subjects that run a chat command's workflow, and the ones that run actions without a workflow.

## Running a command's workflow

`workflow.command.execute` asks the workflow engine to run the workflow a chat
command is linked to, for one invocation. Published by the connectors chat dispatcher once a
command has matched and passed its permission and cooldown checks, after it
has announced the match on `command.<slug>.invoked`, and by the engine api's
`executeCommand` (which publishes it first, then the announcement). `event` is
the announced `command.<slug>.invoked` CloudEvent itself, not a copy: the same
`id`, `time` and `sessionId`, with the command's slug as `data.command`. The
workflow service runs that one workflow (`Engine.RunCommand`), which must have
a trigger of type `"command"` whose `event` matches `event.type`; its trigger
conditions apply, nothing else is checked again.

`data.platform` and the `platform` attribute name the platform the invoking
line was said on, one of the platform gateway's platform ids (`twitch`
today).

```jsonc
// subject: "workflow.command.execute"
{
  "workflowId": "3f1c…",
  "event": {                     // the invocation; the run's ${trigger...}
    "specversion": "1.0.0", "id": "...", "type": "command.hug.invoked", "source": "connectors", "time": "...",
    "sessionId": "...", "platform": "twitch", "triggeredBy": "twitch",
    "data": { "command": "hug", "chatter": "wolfy", "text": "", "args": [], "variables": {}, "rawMessage": "!hug", "platform": "twitch" }
  }
}
```

A workflow with a `"command"` trigger is never offered events, so the
`command.<slug>.invoked` event of the same invocation does not run it a second
time. The subject is reserved: no workflow or module may publish it.

## Running actions without a workflow

`workflow.action.execute` asks the workflow engine to run a list of actions that
belongs to no workflow — the actions of a chat command that has no workflow,
or anything else with actions to run and nothing to hang them on. Published
by the engine api's `runActions(input)` RPC and by the connectors chat dispatcher when such a
chat command matches;
consumed by the workflow service, which runs them through the same executor,
resolver and action handlers a workflow run uses.

```jsonc
// subject: "workflow.action.execute"
{
  "label": "command:hug",        // names the run in the engine's logs
  "actions": [                   // run in order; a step may declare dependsOn
    { "id": "action-1", "action": "chat.reply", "parameters": { "message": "hugs ${trigger.data.chatter}" } }
  ],
  "event": { "id": "...", "type": "command.hug.invoked", "source": "connectors", "time": "...", "data": { } }
}
```

`event` is what the actions resolve `${trigger.data...}` against. The run is
not recorded and emits no `workflow.run.*` lifecycle: both are keyed by a
workflow id this run does not have.
