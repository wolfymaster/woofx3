import type { EngineScope } from "@woofx3/api/api-keys";
import { SCOPE_REFUSED, scopeRefusedMessage } from "@woofx3/api/rpc";

/**
 * A call the session's API key may not make. Its message carries the
 * SCOPE_REFUSED marker, so a capnweb client can tell the refusal from the
 * call failing.
 */
export class ScopeRefused extends Error {
  constructor(call: string, scope: EngineScope) {
    super(scopeRefusedMessage(call, scope));
    this.name = SCOPE_REFUSED;
  }
}
