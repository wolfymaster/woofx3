/**
 * Bun's WebSocket takes request headers as a constructor option; the DOM
 * typings in scope do not know it. The proxy authenticates the upgrade request
 * itself (a browser cannot set that header, the engine can).
 */
const HeaderWebSocket = WebSocket as unknown as new (
  url: string,
  options: { headers: Record<string, string> }
) => WebSocket;

export function dialProxy(url: string, token: string): WebSocket {
  return new HeaderWebSocket(url, { headers: { Authorization: `Bearer ${token}` } });
}
