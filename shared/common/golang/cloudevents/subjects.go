package cloudevents

type Subject string

const (
	// Twitch API commands
	SubjectTwitchApi Subject = "twitchapi"

	// Platform gateway requests, served by the connectors host. Request/reply
	// only: the gateway acts on a platform for the caller, so a workflow, an
	// uploaded module or a test-fire route publishing here would drive the
	// platform rather than ask the engine. Must equal the subjects in
	// shared/common/contracts/platform-gateway.json.
	SubjectPlatformGatewaySend       Subject = "platform.gateway.send"
	SubjectPlatformCapabilitiesGet   Subject = "platform.capabilities.get"
	SubjectPlatformFieldOptionsGet   Subject = "platform.field_options.get"
	SubjectPlatformGatewayAPIExecute Subject = "platform.gateway.api.execute"
	SubjectPlatformGatewayTokenGet   Subject = "platform.gateway.token.get"

	// Workflow events
	SubjectWorkflowRunStart Subject = "workflow.run.start"

	// Run a list of actions that belongs to no workflow -- a chat command's
	// actions, say. Published by anything holding actions to run; the workflow
	// engine runs them through its own executor (Engine.RunActions). The run is
	// not recorded: there is no workflow row to attribute it to.
	SubjectWorkflowActionExecute Subject = "workflow.action.execute"

	// Run the workflow a chat command is linked to, from the
	// `command.<slug>.invoked` event of one invocation. Published by whoever
	// matched the command and checked who may run it (the connectors chat dispatcher, or the api
	// running a command for the dashboard); the workflow engine runs that one
	// workflow (Engine.RunCommand). Its trigger has type "command", so the
	// event the same invocation announces cannot start it a second time.
	SubjectWorkflowCommandExecute Subject = "workflow.command.execute"

	// Run a recorded run again, whole or from one of its steps. Carries the
	// original trigger event and the recorded step outcomes, published by the
	// api after reading them from the db proxy.
	SubjectWorkflowRunReplay Subject = "workflow.run.replay"

	// Workflow run lifecycle, emitted by the engine as a run starts and as it
	// settles. Each carries the triggering event's `triggerId` unchanged, which
	// is the only thing joining a run back to whoever asked for it: the run
	// happens in another process, long after the publish call returned.
	//
	// `workflow.run.started` matters as much as the terminal pair. Nothing else
	// acknowledges that an event matched a workflow at all, so without it a
	// caller cannot tell a slow run from one that never began.
	SubjectWorkflowRunStarted   Subject = "workflow.run.started"
	SubjectWorkflowRunCompleted Subject = "workflow.run.completed"
	SubjectWorkflowRunFailed    Subject = "workflow.run.failed"
	// A run stopped by a cancel request rather than by its own outcome.
	SubjectWorkflowRunCancelled Subject = "workflow.run.cancelled"

	// Stop a run. A request/reply subject: the engine answers with what the
	// cancel did, so the caller can tell a stopped run from a finished one.
	SubjectWorkflowRunCancel Subject = "workflow.run.cancel"

	// Whether the engine could load its stored workflows. The workflow
	// service publishes one snapshot when its first complete load finishes,
	// listing every workflow in error; a consumer replaces its whole view with
	// it (anything unlisted is ok). Data: { workflows: [entry...], at }.
	SubjectWorkflowHealthReported Subject = "workflow.health.reported"

	// One workflow's health changed after the snapshot. Published only on a
	// change, never on every reconcile pass. The data is WorkflowHealth in
	// shared/contracts/workflow/openapi.yaml.
	SubjectWorkflowHealthChanged Subject = "workflow.health.changed"

	// Request/reply: the workflow service answers with every workflow it has
	// tried to load, as WorkflowHealthReply in shared/contracts/workflow/openapi.yaml.
	// `loaded` is false until its first complete load, when the list is still
	// partial.
	SubjectWorkflowHealthGet Subject = "workflow.health.get"

	// DB proxy workflow lifecycle events, as the outbox publishes them:
	// "db.{entityType}.{operation}".
	SubjectDbWorkflowCreated Subject = "db.workflow.created"
	SubjectDbWorkflowUpdated Subject = "db.workflow.updated"
	SubjectDbWorkflowDeleted Subject = "db.workflow.deleted"

	// Module events
	SubjectModuleTriggerRegistered    Subject = "module.trigger.registered"
	SubjectModuleActionRegistered     Subject = "module.action.registered"
	SubjectModuleFunctionRegistered   Subject = "module.function.registered"
	SubjectModuleWidgetRegistered     Subject = "module.widget.registered"
	SubjectModuleTriggerDeregistered  Subject = "module.trigger.deregistered"
	SubjectModuleActionDeregistered   Subject = "module.action.deregistered"
	SubjectModuleFunctionDeregistered Subject = "module.function.deregistered"
	SubjectModuleWidgetDeregistered   Subject = "module.widget.deregistered"
	SubjectModuleAssetRegistered      Subject = "module.asset.registered"
	SubjectModuleAssetDeregistered    Subject = "module.asset.deregistered"

	// Module resource-instance lifecycle. Instances are runtime-created
	// rows of a kind that some installed module declares it provides
	// (counters, future timers / polls / leaderboards, etc.). The engine
	// owns identity; the module owns semantics.
	SubjectModuleResourceInstanceCreated Subject = "module.resource.instance.created"
	SubjectModuleResourceInstanceDeleted Subject = "module.resource.instance.deleted"

	// Module persistent-storage change events. Publishers emit on the
	// per-module subject `module.storage.<moduleId>.changed`; subscribers
	// (api/src/storage-change-emitter.ts) wildcard on the pattern. The
	// CloudEvents `type` is the canonical, non-wildcard string.
	SubjectModuleStorageChanged        Subject = "module.storage.changed"
	SubjectModuleStorageChangedPattern Subject = "module.storage.*.changed"

	// Stream session lifecycle, emitted by the resolver in api/. A session is
	// the logical span a broadcast belongs to and is always present, so
	// `session.started` names the session events are stamped with rather than
	// marking a boundary -- it is re-announced when the resolver starts so a
	// process that restarted learns the current session.
	//
	// `session.ended` fires on a split, NOT on `stream.offline`. Anything that
	// clears session-scoped state must key on it, or a brief dropout wipes
	// exactly the state sessions exist to preserve.
	SubjectSessionStarted Subject = "session.started"
	SubjectSessionEnded   Subject = "session.ended"

	// A viewer's facts crossed a segment's condition, published by the db
	// proxy inside the transaction that changed those facts. The NATS subject
	// equals the CloudEvent type because workflow triggers match on type.
	// The data is ViewerSegmentEdge in shared/contracts/outbox/openapi.yaml.
	SubjectViewerSegmentEntered Subject = "viewer.segment.entered"
	SubjectViewerSegmentLeft    Subject = "viewer.segment.left"

	// A viewer sent a form on the streamer's public user page, published by the
	// db proxy inside the transaction that recorded the submission. As with the
	// segment events, the NATS subject equals the CloudEvent type.
	// The data is UserPageFormSubmission in shared/contracts/outbox/openapi.yaml.
	SubjectUserPageFormSubmitted Subject = "userpage.form.submitted"

	// A row of a database resource instance was created, updated or deleted,
	// published by the db proxy inside the transaction that changed it. Only
	// public columns are carried, since the event feeds the public user page.
	// The data is DatabaseRecordChange in shared/contracts/outbox/openapi.yaml.
	SubjectDatabaseRecordChanged Subject = "database.record.changed"

	// System events
	SubjectMessageBusInit Subject = "MESSAGEBUS_INIT"
)
