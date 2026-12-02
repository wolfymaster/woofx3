import Event from "../BaseEvent";
import { validateWorkflowCommandExecute } from "../messages.validate.gen";
import { encode } from "../utils";
import * as CommandEvent from "./events";

export * from "./events";

type EventTuple = [string, Uint8Array];

type CommandEventPayload = CommandEvent.CommandWorkflowExecution;

export default class CommandEvents {
  constructor(private source: string) {}

  executeWorkflow(event: CommandEvent.CommandWorkflowExecution): EventTuple {
    if (!validateWorkflowCommandExecute(event)) {
      throw new Error(
        `workflow.command.execute breaks its contract: ${validateWorkflowCommandExecute.errors?.[0]?.message}`
      );
    }
    return this.encodeEvent(CommandEvent.EventType.ExecuteWorkflow, event);
  }

  private encodeEvent(type: CommandEvent.EventType, event: CommandEventPayload): EventTuple {
    return [type, encode(Event({ type, source: this.source }, event))];
  }
}
