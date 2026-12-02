// The request to run a command's workflow. Distinct from command.<slug>.invoked
// in Chat/commands.ts, which announces an invocation by a chat user.

import type { SchemaWorkflowCommandExecute } from "../messages.gen";

export enum EventType {
  /** Run the workflow a command is linked to, for one invocation. Handled by the
   *  workflow engine (Engine.RunCommand); reserved, so no workflow or module
   *  can publish it. */
  ExecuteWorkflow = "workflow.command.execute",
}

/**
 * Run a command's workflow for one invocation, as shared/contracts/workflow
 * states it. Sent only after the command matched and passed its checks
 * (enabled, who may run it, cooldown), which is why the engine does not check
 * them again. Its `event` is the invocation's `command.<slug>.invoked` event, the
 * very one announced on that subject, which the run reads as its trigger.
 */
export type CommandWorkflowExecution = SchemaWorkflowCommandExecute;
