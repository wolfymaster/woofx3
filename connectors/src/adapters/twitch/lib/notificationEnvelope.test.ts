import { describe, expect, mock, test } from "bun:test";
import { NotificationEnvelopeListener, currentNotification, type NotificationMeta } from "@woofx3/twitch/notification";

type LogSink = (level: number, message: string) => void;

const DEBUG = 4;

function sinks() {
  return { warn: mock(() => {}), info: mock(() => {}) };
}

/** A listener with Twurple's socket stood in for: tests feed it the log line and the dispatch the socket would make. */
function listenerWithLog() {
  const sink = sinks();
  const listener = new NotificationEnvelopeListener({ apiClient: {} as never }, sink);
  const log = (listener as unknown as { _loggerOptions: { custom: LogSink } })._loggerOptions.custom;
  return { listener, sink, log };
}

function packet(timestamp: unknown): string {
  return `Received data: ${JSON.stringify({ metadata: { message_id: "m1", message_timestamp: timestamp }, payload: {} })}`;
}

describe("NotificationEnvelopeListener", () => {
  test("runs the handler inside the envelope the raw packet and the dispatch gave", () => {
    const { listener, log } = listenerWithLog();
    let seen: NotificationMeta | undefined;
    const subscription = {
      _handleData: async () => {
        await Promise.resolve();
        seen = currentNotification();
      },
    };

    log(DEBUG, packet("2026-01-02T03:04:05.678Z"));
    listener._handleSingleEventPayload(subscription as never, {}, "m1");

    return Promise.resolve().then(() => {
      expect(seen).toEqual({ messageId: "m1", messageTimestamp: new Date("2026-01-02T03:04:05.678Z") });
    });
  });

  const unreadable: Array<[name: string, line: string]> = [
    ["a missing timestamp", `Received data: ${JSON.stringify({ metadata: {} })}`],
    ["a non-date timestamp", packet("not a date")],
    ["a non-string timestamp", packet(5)],
    ["a line that is not JSON", "Received data: {"],
  ];

  test.each(unreadable)("drops a notification after %s and says so", (_name, line) => {
    const { listener, sink, log } = listenerWithLog();
    const handled = mock(async () => {});

    log(DEBUG, line);
    listener._handleSingleEventPayload({ _handleData: handled } as never, {}, "m1");

    expect(handled).not.toHaveBeenCalled();
    expect(sink.warn).toHaveBeenCalledTimes(1);
  });

  test("outside a handler there is no envelope", () => {
    expect(currentNotification()).toBeUndefined();
  });

  test("passes Twurple's info and warning lines to the sink and ignores other debug lines", () => {
    const { sink, log } = listenerWithLog();

    log(3, "Connection established");
    log(2, "Unknown message type");
    log(DEBUG, "Something else");

    expect(sink.info).toHaveBeenCalledWith("twurple: Connection established");
    expect(sink.warn).toHaveBeenCalledWith("twurple: Unknown message type");
    expect(sink.info).toHaveBeenCalledTimes(1);
  });
});
