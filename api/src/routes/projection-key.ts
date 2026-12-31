/**
 * The key an event gives a module's trigger, action or workflow (the db's
 * `projectionKeyFor`). The UI identifies a trigger or action by it, so a
 * listing without it erases the key the UI stored at registration, and it is
 * how the UI knows a workflow came with a module. Empty for a row no module owns.
 */
export function moduleProjectionKey(
  row: { createdByType?: string; createdByRef?: string; manifestId?: string },
  kind: "trigger" | "action" | "workflow"
): string {
  if (row.createdByType !== "MODULE" || !row.createdByRef || !row.manifestId) {
    return "";
  }
  return `${row.createdByRef}:${kind}:${row.manifestId}`;
}
