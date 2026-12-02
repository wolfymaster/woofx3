/**
 * Alert ids dispatched recently. An alert can reach this service under its old
 * and its canonical subject while callers move between the two; the same id
 * must not play twice. Bounded by count, oldest forgotten first, so memory
 * stays flat; an id forgotten that long ago is past the freshness window anyway.
 */
export class SeenAlerts {
  private readonly ids = new Set<string>();

  constructor(private readonly capacity: number) {
    if (!Number.isInteger(capacity) || capacity < 1) {
      throw new Error(`SeenAlerts capacity must be a positive whole number, got ${capacity}`);
    }
  }

  /** True the first time an id is seen, false for a repeat. */
  claim(id: string): boolean {
    if (this.ids.has(id)) {
      return false;
    }
    this.ids.add(id);
    if (this.ids.size > this.capacity) {
      const oldest = this.ids.values().next().value;
      if (oldest !== undefined) {
        this.ids.delete(oldest);
      }
    }
    return true;
  }

  /** Lets an id be claimed again, for an alert that was not played and may be retried. */
  release(id: string): void {
    this.ids.delete(id);
  }
}
