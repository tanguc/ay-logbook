// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

import { readdir, readFile, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';
import { MockProvider } from './fixtures/mock-provider';

const lab = process.argv[2];
const pluginPath = process.argv[3];
if (!lab || !pluginPath) throw new Error('explicit_lab_and_plugin_paths_required');
const mock = new MockProvider();
const base = 'http://127.0.0.1:20129';
let cookie = '';
const cleanup: Array<() => Promise<unknown>> = [];

async function call(endpoint: string, method = 'GET', body?: unknown, headers: Record<string, string> = {}) {
  const response = await fetch(base + endpoint, { method, proxy: '', signal: AbortSignal.timeout(15000), headers: { ...(cookie ? { Cookie: cookie } : {}), ...(body ? { 'Content-Type': 'application/json' } : {}), ...headers }, body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body) });
  const bytes = Buffer.from(await response.arrayBuffer());
  let json: any = {};
  try { json = JSON.parse(bytes.toString()); } catch {}
  if (!response.ok) throw new Error(`${method} ${endpoint}:HTTP_${response.status}`);
  return { response, bytes, json };
}

async function records() {
  const out: any[] = [];
  for (const name of await readdir(join(lab, 'archive-queue'))) {
    if (!/^(?:active|ready)-[a-f0-9]+\.archive$/.test(name)) continue;
    const text = await readFile(join(lab, 'archive-queue', name), 'utf8');
    for (const line of text.split('\n')) { try { out.push(JSON.parse(line)); } catch {} }
  }
  return out;
}

try {
  const env = await readFile(join(lab, 'data/server.env'), 'utf8');
  const password = env.match(/^INITIAL_PASSWORD=(.+)$/m)?.[1];
  if (!password) throw new Error('lab_password_missing');
  const login = await call('/api/auth/login', 'POST', { password });
  cookie = login.response.headers.getSetCookie().map(value => value.split(';')[0]).join('; ');
  if (!cookie) throw new Error('management_session_missing');
  const plugins = await call('/api/plugins');
  if (!plugins.json.plugins?.some((p: any) => p.name === 'llm-archive')) await call('/api/plugins', 'POST', { path: pluginPath });
  await call('/api/plugins/llm-archive/activate', 'POST', {});
  cleanup.push(() => call('/api/plugins/llm-archive/deactivate', 'POST', {}));
  const mockUrl = await mock.start();
  const token = 'synthetic-archive-upstream';
  const node = await call('/api/provider-nodes', 'POST', { name: 'Archive lab only', prefix: 'archivelab', apiType: 'chat', type: 'openai-compatible', baseUrl: mockUrl });
  const providerId = node.json.node.id;
  cleanup.push(() => call(`/api/provider-nodes/${providerId}`, 'DELETE'));
  const connection = await call('/api/providers', 'POST', { provider: providerId, name: 'Archive lab only', apiKey: token, defaultModel: 'test-model', providerSpecificData: { autoFetchModels: false, autoSync: false } }, { 'x-skip-model-sync': 'true' });
  const connectionId = connection.json.connection.id;
  cleanup.push(() => call(`/api/providers/${connectionId}`, 'DELETE'));
  await call(`/api/providers/${connectionId}/test`, 'POST', {});
  const key = await call('/api/keys', 'POST', { name: 'archive-lab-only', allowedConnections: [connectionId] });
  cleanup.push(() => call(`/api/keys/${key.json.id}`, 'DELETE'));
  const cases: Array<Record<string, unknown>> = [];
  for (const [endpoint, stream] of [['/v1/chat/completions', false], ['/v1/chat/completions', true], ['/v1/messages', true], ['/v1/responses', true]] as const) {
    const marker = 'synthetic_' + randomUUID();
    const body = JSON.stringify({ model: 'archivelab/test-model', ...(endpoint === '/v1/responses' ? { input: marker } : { messages: [{ role: 'user', content: marker }] }), max_tokens: 8, stream });
    const before = mock.hits;
    const result = await call(endpoint, 'POST', body, { Authorization: `Bearer ${key.json.key}`, 'x-omniroute-no-cache': 'true', 'x-archive-test': marker });
    if (!stream && result.json.choices?.[0]?.message?.content !== 'archive_lab_ok') throw new Error('client_result_mismatch');
    if (stream && !result.response.headers.get('content-type')?.includes('text/event-stream')) throw new Error('client_stream_missing');
    if (mock.hits - before !== 1) throw new Error('unexpected_mock_call_count');
    let own: any[] = [];
    const deadline = Date.now() + 10000;
    while (Date.now() < deadline) {
      const all = await records();
      const admitted = all.find(event => event.event_type === 'request' && Buffer.from(event.payload_b64 ?? '', 'base64').toString() === body);
      if (admitted) own = all.filter(event => event.capture_id === admitted.capture_id).sort((a, b) => a.event_seq - b.event_seq);
      if (own.some(event => event.event_type === 'completion')) break;
      await new Promise(resolve => setTimeout(resolve, 50));
    }
    if (!own.length) throw new Error('request_not_archived');
    const response = Buffer.concat(own.filter(event => event.event_type === 'response').map(event => Buffer.from(event.payload_b64 ?? '', 'base64')));
    if (!response.equals(result.bytes)) throw new Error('archived_client_bytes_differ');
    if (own.find(event => event.event_type === 'completion')?.outcome !== 'succeeded') throw new Error('capture_not_successful');
    const headersEvent = own.find(event => event.event_type === 'request_headers');
    const capturedHeaders = JSON.parse(Buffer.from(headersEvent?.payload_b64 ?? '', 'base64').toString() || '{}');
    for (const name of Object.keys(capturedHeaders)) if (/^(authorization|proxy-authorization|x-api-key|x-goog-api-key|api-key|cookie|set-cookie)$/i.test(name)) throw new Error('auth_header_archived');
    cases.push({ endpoint, stream, requestBytes: Buffer.byteLength(body), responseBytes: result.bytes.length, events: own.length, mockPosts: 1, rawBytesMatch: true, authHeadersExcluded: true });
  }
  const report = { passed: true, source: 'patched OmniRoute actual loader + plugin child + Go writer + private spool', cases, realProviderCalls: 0, receiverUploads: 0, scope: 'canonical HTTP success paths; interruptions/backpressure have component tests, not a full fault campaign' };
  await writeFile(join(lab, 'data/archive-smoke-result.json'), JSON.stringify(report, null, 2) + '\n', { mode: 0o600 });
  console.log(JSON.stringify(report));
} finally {
  for (const action of cleanup.reverse()) { try { await action(); } catch { console.error('lab_cleanup_action_failed'); } }
  if (cookie) { try { await call('/api/auth/logout', 'POST', {}); } catch {} }
  cookie = '';
  await mock.stop();
}
