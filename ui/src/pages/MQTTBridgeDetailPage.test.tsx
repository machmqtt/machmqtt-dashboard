import { fireEvent, render, screen, waitFor, within, cleanup } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useStore } from '../store/store'
import { MQTTBridgeDetailPage } from './MQTTBridgeDetailPage'

vi.mock('../components/TimeSeriesChart', () => ({
  TimeSeriesChart: ({ yFormatter }: { yFormatter?: (value: number) => string }) => (
    <div data-testid="time-series-chart">{yFormatter?.(1234) ?? 'chart'}</div>
  ),
}))

function json(data: unknown, status = 200) {
  return Promise.resolve(new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  }))
}

function renderPage(role = 'admin') {
  return render(
    <MemoryRouter initialEntries={['/mqtt/bridge%20one/detail']}>
      <Routes><Route path="/mqtt/:bridge/detail" element={<MQTTBridgeDetailPage role={role} />} /></Routes>
    </MemoryRouter>,
  )
}

const nats = {
  connection: {
    connected: true, reconnecting: false, draining: false, url: 'nats://one', server_name: 'n1',
    server_version: '2.12', cluster_name: 'c1', rtt: '1ms', max_payload: 1024, subscriptions: 2,
    reconnects: 1, in_msgs: 2, out_msgs: 3, in_bytes: 4, out_bytes: 5, server_id: 'server-id',
    servers: ['nats://one', 'nats://two'],
  },
  account: { domain: 'D', memory_bytes: 10, store_bytes: 20, streams: 1, consumers: 2 },
  streams: [{ name: 'ORDERS', messages: 3, bytes: 40, consumers: 1, num_subjects: 2, first_seq: 1, last_seq: 3, created: '2026-01-01T00:00:00Z' }],
  kv_buckets: [{ bucket: 'SESSIONS', values: 2, bytes: 10, ttl: '1h' }],
}

const metrics = new Proxy({
  drained: 1,
  consumer_pending_messages: -1,
  auth_latency_seconds_sum: 2,
  auth_latency_seconds_count: 1,
  publish_latency_seconds_sum: 0.0002,
  publish_latency_seconds_count: 1,
  connack_rejected_by_reason: { '0x88': 2 },
  suback_rejected_by_reason: { '0x87': 1 },
  disconnects_sent_by_reason: { '0x93': 1 },
  nats_stream_max_consumers: { int_msgs: 2147483647, int_pubrel: -1, int_dlq: 0, int_qos2in: 5000 },
  instance_id: 'i1',
  uncurated: { 'new_metric{label="x"}': 4 },
  uncurated_help: { new_metric: 'A newly observed metric' },
}, { get: (target, key) => Reflect.get(target, key) ?? 1 })

const pool = {
  size: 4,
  slots: [
    { index: 0, connected: true, sub_count: 0, pub_count: 1, flush_count: 2 },
    { index: 1, connected: true, sub_count: 5, pub_count: 2, flush_count: 3 },
    { index: 2, connected: false, sub_count: 1, pub_count: 0, flush_count: 0 },
  ],
}

const cluster = {
  available: true,
  cluster: {
    local_instance_id: 'i1', local_connections: 3, takeover_order_skew: 2,
    instances: [
      { instance_id: 'i1', self: true, addr: 'one', clients: 1, started_at: '2026-01-01T00:00:00Z', last_seen_ms: 500 },
      { instance_id: 'i2', addr: 'two', clients: 2, last_seen_ms: 35_000 },
      { instance_id: 'i3', addr: 'three', clients: 3, last_seen_ms: 120_000 },
      { instance_id: 'i4', addr: 'four', clients: 4, last_seen_ms: 7_200_000 },
    ],
    hmac_failures: { i2: 2 },
  },
}

const license = {
  available: true, status: 'expired', license_id: 'L1', company: 'Example', contact: 'Admin',
  email: 'admin@example.com', kind: 'enterprise', tier: 'pro', max_connections: 100, max_qos: 2,
  connections_local: 3, connections_global: 5, instances: 2, expires_at: '2026-01-01', grace_days: 7,
  capacity_clamped: true, clamp_floor: 10, block_reason: 'expired', degraded: true,
  degraded_reason: 'peer unavailable', effective_aggregate_msgs_per_sec: 50,
  aggregate_msgs_per_sec: 100, aggregate_burst_msgs_per_sec: 200, aggregate_burst_window_sec: 2,
  max_client_msgs_per_sec: 20,
}

// Serves the page a metrics snapshot made of the given keys (plus the empty reason
// maps the page iterates) and opens the Metrics tab. Unlike the default `metrics`
// fixture, an unset key stays undefined instead of reading 1, so a row that shows
// the wrong key cannot hide behind a default.
async function openMetricsTab(snapshot: Record<string, unknown>, natsDiag: unknown = nats) {
  const body = {
    connack_rejected_by_reason: {}, suback_rejected_by_reason: {}, disconnects_sent_by_reason: {},
    uncurated: {}, uncurated_help: {},
    ...snapshot,
  }
  vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
    const url = String(input)
    if (url.includes('/metrics/mqtt')) return json({ points: [] })
    if (url.endsWith('/diag')) return json(natsDiag)
    if (url.endsWith('/metrics')) return json(body)
    if (url.endsWith('/pool')) return json(pool)
    if (url.endsWith('/license')) return json(license)
    if (url.endsWith('/cluster')) return json(cluster)
    if (url.endsWith('/readyz')) return json({})
    return json({}, 404)
  })
  renderPage('viewer')
  await screen.findByText('JetStream Account')
  fireEvent.click(screen.getByRole('button', { name: 'Metrics' }))
}

describe('MQTTBridgeDetailPage', () => {
  beforeEach(() => useStore.setState({ activeEnv: 'prod', toasts: [] }))

  it('shows a bridge that only pushes its metrics as fenced', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = String(input)
      if (url.includes('/metrics/mqtt')) return json({ points: [] })
      if (url.endsWith('/metrics')) return json({ ...metrics, self_fenced: 1 })
      return json({ available: false })
    })

    renderPage()
    expect(await screen.findByText('Fenced')).toBeInTheDocument()
  })

  it('renders every rich diagnostic tab and performs cluster/admin operations', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation((input, init) => {
      const url = String(input)
      if (url.includes('/metrics/mqtt')) return json({ points: [{ ts: 1, connections_active: 2, go_heap_inuse_bytes: 10 }] })
      if (url.includes('/cluster/inspect')) return json({ found: true, inspect: { instance_id: 'i2', client: { id: 'client-1', nested: { ok: true } } } })
      if (url.includes('/admin/')) {
        if (url.endsWith('/drain')) return json({ drained: true })
        if (url.endsWith('/undrain')) return json({ drained: false })
        if (url.endsWith('/reload')) return json({ reloaded: true })
        if (url.endsWith('/cluster-kick-client')) return json({ kicked: 1 })
        if (url.endsWith('/cluster-kick-by-username')) return json({ kicked_locally: 2 })
        return json({ kicked_locally: true })
      }
      if (url.endsWith('/diag/config')) return json({ version: '1.2.3', config_path: '/etc/mqtt.yaml', config: { listener: { port: 1883 } } })
      if (url.endsWith('/diag')) return json(nats)
      if (url.endsWith('/metrics')) return json(metrics)
      if (url.endsWith('/pool')) return json(pool)
      if (url.endsWith('/license')) return json(license)
      if (url.endsWith('/cluster')) return json(cluster)
      if (url.endsWith('/readyz')) return json({ jetstream_degraded: true, fenced: true })
      return json({ method: init?.method }, 404)
    })

    renderPage()
    expect(await screen.findByText('JetStream Account')).toBeInTheDocument()
    expect(screen.getAllByText('Draining').length).toBeGreaterThan(0)
    expect(screen.getByText('JS Degraded')).toBeInTheDocument()
    expect(screen.getByText('Fenced')).toBeInTheDocument()
    expect(screen.getByText('ORDERS')).toBeInTheDocument()
    expect(screen.getByText('SESSIONS')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Metrics' }))
    expect(await screen.findByText('Sockets (raw transport accepts)')).toBeInTheDocument()
    expect(screen.getByText('n/a (JS unavailable)')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '24h' }))

    fireEvent.click(screen.getByRole('button', { name: 'Connection Pool' }))
    expect(await screen.findByText('Subscription Distribution')).toBeInTheDocument()
    expect(screen.getByText('All Slots')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Cluster' }))
    expect(await screen.findByText('HMAC Failures by Source Instance')).toBeInTheDocument()
    const inspectInput = screen.getByPlaceholderText('MQTT client ID')
    fireEvent.keyDown(inspectInput, { key: 'Enter' })
    fireEvent.change(inspectInput, { target: { value: 'client-1' } })
    fireEvent.keyDown(inspectInput, { key: 'Enter' })
    expect(await screen.findByText('Found on instance')).toBeInTheDocument()
    expect(screen.getByText('{"ok":true}')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'License' }))
    expect(await screen.findByText(/License expired/)).toBeInTheDocument()
    expect(screen.getByText(/Capacity clamped/)).toBeInTheDocument()
    expect(screen.getByText('Rate Limits (Fleet)')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Config' }))
    expect(await screen.findByText('Running Configuration')).toBeInTheDocument()
    expect(screen.getByText(/1883/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Admin' }))
    expect(await screen.findByText('This Instance')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Drain' }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    fireEvent.click(screen.getByRole('button', { name: 'Drain' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(useStore.getState().toasts.at(-1)?.message).toContain('instance draining'))

    const clientID = screen.getByPlaceholderText('client ID')
    fireEvent.change(clientID, { target: { value: 'client-1' } })
    const clientKick = within(clientID.parentElement!).getByRole('button', { name: 'Kick' })
    fireEvent.click(clientKick)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('cluster-kick-client'), expect.objectContaining({ method: 'POST' })))

    const username = screen.getByPlaceholderText('username')
    fireEvent.change(username, { target: { value: 'operator' } })
    fireEvent.click(within(username.parentElement!).getByRole('button', { name: 'Kick' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('cluster-kick-by-username'), expect.objectContaining({ method: 'POST' })))

    fireEvent.click(screen.getByRole('button', { name: 'Kick All (local)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('kick-all-clients'), expect.objectContaining({ method: 'POST' })))

    fireEvent.click(screen.getByRole('button', { name: 'Kick All (cluster)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining('cluster-kick-all'), expect.objectContaining({ method: 'POST' })))
  })

  it('shows unavailable states, total load failure, and failed admin/inspect requests', async () => {
    let phase = 'empty'
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = String(input)
      if (url.includes('/metrics/mqtt')) return json({ points: [] })
      if (url.includes('/cluster/inspect')) return phase === 'network' ? Promise.reject(new Error('offline')) : json({}, 503)
      if (url.includes('/admin/')) return phase === 'network' ? Promise.reject(new Error('offline')) : json({ error: 'disabled' }, 403)
      if (phase === 'all-fail') return Promise.reject(new Error('offline'))
      if (url.endsWith('/cluster')) return json({ available: false, reason: 'cluster disabled' })
      if (url.endsWith('/license')) return json({ available: false, reason: 'license disabled' })
      if (url.endsWith('/diag/config')) return json({ available: false, reason: 'config disabled' })
      if (url.endsWith('/readyz')) return json({})
      return json(null)
    })

    const view = renderPage('admin')
    expect(await screen.findByText('NATS diagnostics not available')).toBeInTheDocument()
    for (const [tab, text] of [
      ['Metrics', 'Metrics not available'], ['Connection Pool', 'Connection pool not available (pool_size may be 0)'],
      ['Cluster', 'cluster disabled'], ['License', 'license disabled'], ['Config', 'config disabled'],
    ]) {
      fireEvent.click(screen.getByRole('button', { name: tab }))
      expect(await screen.findByText(text)).toBeInTheDocument()
    }

    fireEvent.click(screen.getByRole('button', { name: 'Admin' }))
    fireEvent.click(screen.getByRole('button', { name: 'Reload Config' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(useStore.getState().toasts.at(-1)?.message).toContain('disabled'))
    phase = 'network'
    fireEvent.click(screen.getByRole('button', { name: 'Undrain' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(useStore.getState().toasts.at(-1)?.message).toContain('network error'))
    view.unmount()

    phase = 'all-fail'
    renderPage('viewer')
    expect(await screen.findByText(/Could not load any details/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Admin' })).not.toBeInTheDocument()
  })

  it('renders the JetStream health pair unhealthy arms (#164)', async () => {
    // Plain object, not the rich test's Proxy: JSON.stringify serializes only
    // explicit keys anyway, and these four are exactly the arms under test.
    const unhealthyMetrics = {
      jetstream_available: 0,
      jetstream_transitions: 5,
      op_queue_dropped_worker_abort: 0,
      retained_delivery_truncated: 0,
    }
    await openMetricsTab(unhealthyMetrics)
    // Live gauge: 0 must render the Unavailable arm with the alert class;
    // flips at 5 (>2) takes the flapping-amber arm. Both are the opposite
    // arms from the rich-render test, whose fixture leaves these fields at 1
    // or absent.
    expect(await screen.findByText('Unavailable')).toBeInTheDocument()
    expect(screen.getByText('JetStream Flips')).toBeInTheDocument()
    expect(screen.getByText('Dropped: Worker Abort')).toBeInTheDocument()
  })

  it('renders the NATS version gate and each stream consumer limit', async () => {
    // Plain object so the unsupported arm (0) is not turned into 1 by the rich
    // Proxy, and one stream per rendering rule: MaxInt32, a real limit, -1 and 0
    // (both unset). A missing gauge must read as unknown, not as unsupported.
    const unsupportedMetrics = {
      nats_server_version_supported: 0,
      nats_stream_max_consumers: { int_msgs: 2147483647, int_pubrel: -1, int_dlq: 0, int_qos2in: 5000 },
    }
    await openMetricsTab(unsupportedMetrics)
    const chip = (await screen.findByText('Unsupported')).closest('div')
    expect(chip?.className).toMatch(/amber/)
    // The row is the label's parent: the limit is its sibling, not inside the label.
    for (const [stream, shown] of [['int_msgs', 'unlimited'], ['int_pubrel', 'unset'], ['int_dlq', 'unset'], ['int_qos2in', '5.0K']]) {
      expect(screen.getByText(stream).parentElement).toHaveTextContent(shown)
    }
  })

  it('shows an unknown NATS version gate, not Unsupported, for a broker that does not report it', async () => {
    // Brokers before v1.2.1 never emit the gauge, and a mixed fleet must not
    // paint every one of them amber.
    await openMetricsTab({})
    const value = (await screen.findByText('NATS Server Version')).nextElementSibling
    expect(value).toHaveTextContent('—')
    expect(value?.className).not.toMatch(/amber/)
    expect(screen.queryByText('Unsupported')).not.toBeInTheDocument()
  })

  it('renders the four v1.2 tag-tip counters under their own labels', async () => {
    // One table drives both the payload and the assertions, with four DISTINCT
    // values, and each value is looked up inside its own row's container: a
    // page-wide lookup would pass a pairwise binding swap, since all four
    // numbers would still be somewhere on the page. Values stay below 1,000
    // because formatNumber abbreviates from there ("30.0K"), which would
    // collapse four distinct inputs into one rendering.
    const rows: Array<[string, string, number]> = [
      ['outbound_over_ceiling_sweeps', 'Over-Ceiling Sweeps', 119],
      ['outbound_evict_no_candidate_sweeps', 'No-Candidate Sweeps', 227],
      ['topic_levels_exceeded', 'Topic Levels Exceeded', 331],
      ['qos2_await_rel_expired', 'QoS 2 PUBREL Timeouts', 449],
    ]
    await openMetricsTab(Object.fromEntries(rows.map(([key, , value]) => [key, value])))
    for (const [, label, value] of rows) {
      const row = (await screen.findByText(label)).parentElement!
      expect(within(row).getByText(String(value))).toBeInTheDocument()
    }
  })

  it.each([
    ['non-zero', 7, /amber/],
    ['zero', 0, /^(?!.*amber)/],
  ])('renders the v1.2.1 delivery counters, foreign packet ID %s', async (_arm, foreign, foreignClass) => {
    // Distinct values per row, each looked up inside its own row so a swapped
    // binding fails. Only the foreign-packet-ID counter is an anomaly (expected
    // zero), so only it carries the warning colour, and only when non-zero.
    const rows: Array<[string, string, number]> = [
      ['msgs_dropped_before_connack', 'Dropped Before CONNACK', 113],
      ['msgs_redelivery_foreign_packet_id', 'Redelivery Foreign Packet ID', foreign],
    ]
    await openMetricsTab(Object.fromEntries(rows.map(([key, , value]) => [key, value])))
    for (const [, label, value] of rows) {
      const row = (await screen.findByText(label)).parentElement!
      const shown = within(row).getByText(String(value))
      expect(shown).toBeInTheDocument()
      const warns = label === 'Redelivery Foreign Packet ID'
      expect(shown.className).toMatch(warns ? foreignClass : /^(?!.*amber)/)
    }
  })

  it.each([
    ['non-zero', 9, true],
    ['zero', 0, false],
  ])('renders the completed-delivery ledger, evicted %s', async (_arm, evicted, warns) => {
    // The size gauge is plain state and never warns; only early evictions do,
    // because each one can turn a JetStream redelivery into a duplicate. The
    // warning must be more than a colour: a "warning" cue sits in the row.
    const rows: Array<[string, string, number, boolean]> = [
      ['completed_delivery_records', 'Completed Delivery Records', 131, false],
      ['completed_delivery_records_evicted', 'Completed Delivery Records Evicted', evicted, warns],
    ]
    await openMetricsTab(Object.fromEntries(rows.map(([key, , value]) => [key, value])))
    for (const [, label, value, warned] of rows) {
      const row = (await screen.findByText(label)).parentElement!
      expect(within(row).getByText(String(value), { exact: false })).toBeInTheDocument()
      const cue = within(row).queryByText(/warning:/)
      expect(cue !== null).toBe(warned)
      expect(row.querySelector('[class*="amber"]') !== null).toBe(warned)
    }
  })

  // Toned counters on a broker that reports them: zero is plain, anything above
  // it takes the row's tone with its cue, and absent (an older broker) is a dash,
  // not 0.
  const TONED_ROWS = [
    ['scram_sessions_refused', 'SCRAM Sessions Refused', 'amber'],
    ['shared_groups_refused', 'Shared Groups Refused', 'amber'],
    ['outbound_control_reserve_used', 'Outbound Control Reserve Used', 'amber'],
    ['replace_overlap_dedupe_overflow', 'Replace: Possible Duplicates', 'amber'],
    ['replace_owed_unconfirmed', 'Replace: Loss Unconfirmed', 'red'],
    ['msgs_resume_missing', 'Resume: Messages Lost', 'red'],
    ['msgs_resume_missing_unproven', 'Resume: Loss Unproven', 'amber'],
    ['session_persist_failed_before_ack', 'Session Persist: Before Ack', 'red'],
    ['session_persist_handover_lost', 'Session Persist: Handover Lost', 'red'],
    ['session_handover_teardown_unfinished', 'Handover Teardown Unfinished', 'red'],
    ['cluster_takeover_release_timeouts', 'Takeover Release Timeouts', 'red'],
    ['session_discards_owed', 'Discards Owed', 'amber'],
    ['session_discards_refused', 'Discards Refused', 'amber'],
    ['session_discards_abandoned', 'Discards Abandoned', 'red'],
    ['session_resume_consumer_unread', 'Resume Refused: Consumer Unread', 'amber'],
    ['session_resume_bindings_unread', 'Resume Refused: Bindings Unread', 'amber'],
    ['session_resume_consumer_appeared', 'Resume Refused: Consumer Appeared', 'amber'],
    ['session_resume_restore_failed', 'Resume Refused: Restore Failed', 'amber'],
    ['retained_refused', 'Retained Refused: Limit', 'amber'],
    ['delivery_handback_abandoned', 'Hand-Backs Abandoned', 'amber'],
  ] as const
  const TONE_CUES = { amber: /warning:/, red: /critical:/ } as const
  const TONED_ARMS = [
    ['absent', undefined, '—', false],
    ['zero', 0, '0', false],
    ['non-zero', 6, '6', true],
  ] as const

  it.each(TONED_ROWS.flatMap(([key, label, tone]) => TONED_ARMS.map(([arm, value, shown, flagged]) => [key, label, arm, value, shown, tone, flagged] as const)))(
    'renders %s (%s) as %s: tone cue beyond colour only when non-zero',
    async (key, label, _arm, value, shown, tone, flagged) => {
      await openMetricsTab({ [key]: value })
      const row = (await screen.findByText(label)).parentElement!
      expect(within(row).getByText(shown, { exact: false })).toBeInTheDocument()
      expect(within(row).queryByText(TONE_CUES[tone]) !== null).toBe(flagged)
      expect(row.querySelector(`[class*="${tone}"]`) !== null).toBe(flagged)
      expect(row.querySelector('[class*="amber"], [class*="red"]') !== null).toBe(flagged)
    },
  )

  it.each([
    ['Shared Messages Released', { shared_msgs_released: 77 }, '77'],
    ['Shared Messages Released', {}, '—'],
    ['Shared Messages Returned', { shared_msgs_returned: 78 }, '78'],
    ['Shared Messages Returned', {}, '—'],
    ['Reserved Packet IDs', { packet_ids_reserved: 79 }, '79'],
    ['Reserved Packet IDs', {}, '—'],
  ])('renders %s as a plain row for %o', async (label, snapshot, shown) => {
    // Not an anomaly: no warning cue and no tint, whatever the value.
    await openMetricsTab(snapshot)
    const row = (await screen.findByText(label)).parentElement!
    expect(within(row).getByText(shown)).toBeInTheDocument()
    expect(within(row).queryByText(/warning:/)).toBeNull()
    expect(row.querySelector('[class*="amber"], [class*="red"]')).toBeNull()
  })

  it.each([
    ['Shared Group Consumers', { shared_group_consumers: 512 }, '512'],
    ['Shared Group Consumers', {}, '—'],
    ['Shared Group Limit', { shared_group_limit: 512 }, '512'],
    ['Shared Group Limit', {}, '—'],
    ['Dropped: Retry Queue Full', { will_dropped_retry_full: 512 }, '512'],
  ])('renders the row %s for %o as %s', async (label, snapshot, shown) => {
    await openMetricsTab(snapshot)
    const row = (await screen.findByText(label)).parentElement!
    expect(within(row).getByText(shown)).toBeInTheDocument()
  })

  it.each([
    [1, 'Loaded', false],
    [0, 'Not loaded', true],
    [undefined, '—', false],
  ] as const)('renders retained_loaded = %s as %s, flagged only at 0', async (loaded, shown, flagged) => {
    await openMetricsTab({ retained_loaded: loaded })
    const value = (await screen.findByText('Retained Load')).nextElementSibling!
    expect(value).toHaveTextContent(shown)
    expect(/warning:/.test(value.textContent ?? '')).toBe(flagged)
  })

  // The broker sets queue, busy and size together, at its first 15 s sample.
  const sampledPool = { slow_op_pool_queue_depth: 0, slow_op_pool_busy_workers: 0, slow_op_pool_workers: 8 }
  it.each([
    ['slow_op_pool_queue_depth', 'Subscribe Pool Queue'],
    ['slow_op_pool_busy_workers', 'Subscribe Pool Busy'],
    ['slow_op_pool_workers', 'Subscribe Pool Workers'],
    ['slow_op_pool_rejected', 'Subscribe Pool Rejected'],
    ['reauth_pool_rejected', 'Re-auth Pool Rejected'],
    ['consumer_change_waits_given_up', 'Consumer Change Waits Given Up'],
    ['consumer_deletes_untracked', 'Consumer Deletes Untracked'],
    ['consumer_deletes_given_up', 'Consumer Deletes Given Up'],
  ])('shows %s as reported, and a dash for a broker without it', async (key, label) => {
    await openMetricsTab({ ...sampledPool, [key]: 31149 })
    expect((await screen.findByText(label)).nextElementSibling!).toHaveTextContent('31.1K')
    cleanup()
    await openMetricsTab({})
    expect((await screen.findByText(label)).nextElementSibling!).toHaveTextContent('—')
  })

  const poolRows = ['Subscribe Pool Queue', 'Subscribe Pool Busy', 'Subscribe Pool Workers']
  it.each([
    ['before the first sample', 0, 0, 0, ['—', '—', '—'], false],
    ['idle', 0, 0, 8, ['0', '0', '8'], false],
    ['all busy, nothing waiting', 0, 8, 8, ['0', '8', '8'], false],
    ['waiting with a worker free', 3, 7, 8, ['3', '7', '8'], false],
    ['waiting with all busy', 3, 8, 8, ['3', '8', '8'], true],
  ] as const)('subscription pool %s', async (_arm, queue, busy, workers, shown, queueing) => {
    await openMetricsTab({ slow_op_pool_queue_depth: queue, slow_op_pool_busy_workers: busy, slow_op_pool_workers: workers })
    await screen.findByText(poolRows[0])
    const values = poolRows.map((label) => screen.getByText(label).nextElementSibling!)
    values.forEach((value, i) => expect(value).toHaveTextContent(shown[i]))
    expect(values.map((value) => /warning:/.test(value.textContent ?? ''))).toEqual([queueing, queueing, false])
  })

  it('says that JetStream reads unavailable where it is disabled', async () => {
    await openMetricsTab({ jetstream_available: 0 })
    const label = await screen.findByText('JetStream (Live)')
    expect(label.getAttribute('title')).toContain('nats.jetstream: disabled')
  })

  it.each([
    [1, 'Needed', true],
    [0, 'Not needed', false],
    [undefined, '—', false],
  ] as const)('renders jetstream_restart_needed = %s as %s, flagged only at 1', async (needed, shown, flagged) => {
    await openMetricsTab({ jetstream_restart_needed: needed })
    const value = (await screen.findByText('Restart for JetStream')).nextElementSibling!
    expect(value).toHaveTextContent(shown)
    expect(/warning:/.test(value.textContent ?? '')).toBe(flagged)
  })

  it.each([
    ['auth_fail_refused_without_error', 'Refused Without Error'],
    ['auth_fail_no_topic_claims', 'No Topic Claims'],
    ['rejected_session_identity', 'Session of Another Login'],
    ['self_fence_total', 'Times Fenced'],
    ['bridge_consumer_core_shared_force_disconnected', 'Core Shared Force-Disconnected'],
    ['session_owner_unknown_retries', 'Owner Unknown Retries'],
    ['session_sweep_expired', 'Swept: Expired'],
    ['shared_groups_ended', 'Shared Groups Ended'],
  ].flatMap(([key, label]) => [[key, label, 9, '9'], [key, label, undefined, '—']] as const))('renders the informational counter %s (%s) = %s without a tone', async (key, label, count, shown) => {
    await openMetricsTab({ [key]: count })
    // The row's own label: a footnote may name the same counter.
    const row = (await screen.findByText(label, { selector: 'div' })).parentElement!
    expect(within(row).getByText(shown)).toBeInTheDocument()
    expect(row.querySelector('[class*="amber"], [class*="red"]')).toBeNull()
  })

  it.each([
    ['resume_read_failures', 'no_turn', 'Resume Read Failed: No Turn', true],
    ['resume_read_failures', 'stalled', 'Resume Read Failed: Stalled', true],
    ['resume_read_failures', 'error', 'Resume Read Failed: Stream Error', true],
    ['session_sweep_skipped', 'unmarked', 'Sweep Skipped: Unmarked', false],
    ['session_sweep_skipped', 'cached', 'Sweep Skipped: Cached', false],
    ['session_sweep_skipped', 'lease_claimed', 'Sweep Skipped: Lease Claimed', false],
    ['session_sweep_skipped', 'will_stored', 'Sweep Skipped: Will Stored', false],
    ['session_sweep_skipped', 'consumer_in_use', 'Sweep Skipped: Consumer In Use', false],
    ['session_sweep_skipped', 'changed', 'Sweep Skipped: Changed', false],
    ['session_sweep_skipped', 'read_failed', 'Sweep Skipped: Read Failed', true],
    ['shared_groups_kept', 'members', 'Shared Group Kept: Members', false],
    ['shared_groups_kept', 'attached', 'Shared Group Kept: Attached', false],
    ['shared_groups_kept', 'untracked', 'Shared Group Kept: Untracked', false],
    ['shared_groups_kept', 'failed', 'Shared Group Kept: Store Failed', true],
  ] as const)('renders %s %s beside its label, flagged only if it is a fault', async (family, key, label, flagged) => {
    await openMetricsTab({ [family]: { [key]: 9 } })
    const value = (await screen.findByText(label)).nextElementSibling!
    expect(value).toHaveTextContent('9')
    expect(/warning:/.test(value.textContent ?? '')).toBe(flagged)
  })

  it.each([
    ['resume_read_failures', 'Resume Read Failed: No Turn'],
    ['session_sweep_skipped', 'Sweep Skipped: Read Failed'],
    ['shared_groups_kept', 'Shared Group Kept: Store Failed'],
  ])('renders %s as a dash without a cue for a broker that does not report it', async (family, label) => {
    await openMetricsTab({ [family]: undefined })
    const value = (await screen.findByText(label)).nextElementSibling!
    expect(value).toHaveTextContent('—')
    expect(value.textContent).not.toMatch(/warning:|critical:/)
  })

  it.each([
    ['absent', undefined, '—', false],
    ['no limit', -1, '—', false],
    ['full', 0, '0 B', true],
    ['below the max payload', 1023, '1.0 KB', true],
    ['at the max payload', 1024, '1.0 KB', false],
  ] as const)('renders message stream headroom, %s', async (_arm, headroom, shown, flagged) => {
    await openMetricsTab({ msg_stream_headroom_bytes: headroom })
    const value = (await screen.findByText('Message Stream Headroom')).nextElementSibling!
    expect(value).toHaveTextContent(shown)
    expect(/critical:/.test(value.textContent ?? '')).toBe(flagged)
  })

  it.each([
    ['reported as 0', 0, 1000, true],
    ['reported as 0', 0, 2_000_000, false],
    ['absent', undefined, 1000, true],
    ['absent', undefined, 2_000_000, false],
  ] as const)('assumes the default max payload when it is %s (%s), headroom %s', async (_arm, maxPayload, headroom, flagged) => {
    await openMetricsTab({ msg_stream_headroom_bytes: headroom }, { ...nats, connection: { ...nats.connection, max_payload: maxPayload } })
    const value = (await screen.findByText('Message Stream Headroom')).nextElementSibling!
    expect(/critical:/.test(value.textContent ?? '')).toBe(flagged)
  })

  it('shows a reason this dashboard does not know as a plain row under its own name', async () => {
    await openMetricsTab({ session_sweep_skipped: { added_later: 9 } })
    const value = (await screen.findByText('Sweep Skipped: added_later')).nextElementSibling!
    expect(value).toHaveTextContent('9')
    expect(value.textContent).not.toMatch(/warning:|critical:/)
  })

  it.each([
    ['absent', undefined, '—'],
    ['none seen', 0, 'None seen'],
    ['completed', 1893456000, new Date(1893456000 * 1000).toLocaleString()],
  ])('renders the last completed session sweep, %s', async (_arm, completed, shown) => {
    await openMetricsTab({ session_sweep_completed: completed })
    const row = (await screen.findByText('Last Completed Sweep')).parentElement!
    expect(within(row).getByText(shown)).toBeInTheDocument()
    expect(row.querySelector('[class*="amber"], [class*="red"]')).toBeNull()
  })

  const WILL_RESTORE_ROWS = [
    ['fired', 'Restored: Fired'],
    ['rearmed', 'Restored: Re-armed'],
    ['owner_live', 'Restored: Owner Live'],
    ['owner_undetermined', 'Restored: Owner Undetermined'],
    ['not_claimed', 'Restored: Not Claimed'],
  ] as const

  it.each([
    ['reported, all outcomes', { fired: 1, rearmed: 2, owner_live: 3, owner_undetermined: 0, not_claimed: 0 }],
    ['older broker, key absent', undefined],
  ])('renders each will-restore outcome beside its own count, %s', async (_arm, willRestore) => {
    await openMetricsTab({ will_restore: willRestore })
    for (const [key, label] of WILL_RESTORE_ROWS) {
      const value = (await screen.findByText(label)).nextElementSibling!
      expect(value).toHaveTextContent(willRestore ? String(willRestore[key]) : '—')
      expect(value.textContent).not.toMatch(/warning:|⚠/)
    }
  })

  it.each(WILL_RESTORE_ROWS.slice(3, 4))('flags a will-restore %s count with a warning cue beyond colour, and no other outcome', async (key, label) => {
    // not_claimed is non-zero too: it is expected when instances start together, so it must not warn.
    const counts = { fired: 5, rearmed: 5, owner_live: 5, owner_undetermined: 0, not_claimed: 3 }
    await openMetricsTab({ will_restore: { ...counts, [key]: 2 } })
    const value = (await screen.findByText(label)).nextElementSibling!
    expect(value).toHaveTextContent('2')
    expect(value.textContent).toMatch(/⚠/)
    expect(within(value as HTMLElement).getByText(/warning/)).toBeInTheDocument()
    for (const [otherKey, otherLabel] of WILL_RESTORE_ROWS) {
      if (otherKey === key) continue
      expect((await screen.findByText(otherLabel)).nextElementSibling!.textContent).not.toMatch(/⚠/)
    }
  })

  it('shows the completed-delivery ledger as absent, not as a healthy 0, for a broker that does not report it', async () => {
    await openMetricsTab({})
    for (const label of ['Completed Delivery Records', 'Completed Delivery Records Evicted']) {
      const row = (await screen.findByText(label)).parentElement!
      expect(within(row).getByText('—')).toBeInTheDocument()
      expect(within(row).queryByText(/warning:/)).toBeNull()
    }
  })

  it('renders the v1.2.1 token-revocation, NATS-close and unknown-reason counters under their own labels', async () => {
    // Distinct values per row, each looked up inside its own row so a swapped
    // binding fails. Unknown Metric Reason is a broker-bug canary (expected 0),
    // so it alone turns red when non-zero.
    const rows: Array<[string, string, number]> = [
      ['auth_fail_token_revoked', 'Token Revoked', 121],
      ['per_client_nats_conn_closed', 'Per-client NATS Conns Closed', 122],
      ['jti_denylist_entries', 'Entries', 123],
      ['jti_denylist_malformed', 'Malformed Entries', 124],
      ['jti_denylist_sweep_failures', 'Sweep Failures', 125],
      ['metric_unknown_reason', 'Unknown Metric Reason', 126],
    ]
    await openMetricsTab(Object.fromEntries(rows.map(([key, , value]) => [key, value])))
    for (const [, label, value] of rows) {
      const row = (await screen.findByText(label)).parentElement!
      const shown = within(row).getByText(String(value))
      const tone = { 'Malformed Entries': /amber/, 'Sweep Failures': /amber/, 'Unknown Metric Reason': /red/ }[label]
      expect(shown.className).toMatch(tone ?? /^(?!.*(amber|red))/)
    }
  })

  it.each([
    ['not loaded yet', 1, 0, true],
    ['loaded', 1, 1, false],
    // JetStream disabled with OAuth2: synced reads 0 because there is no store,
    // but active is 0 too, so the broker is configured without revocation. Paging
    // on synced alone would alert on every such deployment.
    ['revocation off by configuration', 0, 0, false],
    ['no OAuth2', 0, 1, false],
  ])('warns the revoked-token list is missing only when it is expected and absent: %s', async (_arm, active, synced, warns) => {
    await openMetricsTab({ jti_denylist_active: active, jti_denylist_synced: synced })
    await screen.findByText('Token Revocation (JTI Denylist)')
    const banner = screen.queryByText(/serving without revocation/)
    if (warns) {
      expect(banner).toBeInTheDocument()
    } else {
      expect(banner).not.toBeInTheDocument()
    }
  })

  it('shows the revoked-token gauges as unknown, with no banner, for a broker that does not report them', async () => {
    // Brokers before v1.2.1 never emit the pair; a 0 would read as "serving
    // without revocation" next to a hint that says synced is always 1 without OAuth2.
    await openMetricsTab({})
    for (const label of ['Revocation Active', 'List Synced']) {
      const value = (await screen.findByText(label)).nextElementSibling
      expect(value).toHaveTextContent('—')
    }
    expect(screen.queryByText(/serving without revocation/)).not.toBeInTheDocument()
  })

  it.each([
    ['one lapsed', { clustering: 0, per_client_jwt: 1, audit_file: 0 }, 'per_client_jwt'],
    ['several lapsed', { clustering: 1, per_client_jwt: 0, audit_file: 1 }, 'clustering, audit_file'],
    ['none lapsed', { clustering: 0, per_client_jwt: 0, audit_file: 0 }, null],
    ['older broker, key absent', undefined, null],
  ])('warns naming the licensed capabilities still running without a grant: %s', async (_arm, lapsed, named) => {
    await openMetricsTab({ license_capability_lapsed: lapsed })
    await screen.findByText('License Rejections')
    const banner = screen.queryByText(/Running without a licence grant/)
    if (named === null) {
      expect(banner).not.toBeInTheDocument()
    } else {
      expect(banner).toBeInTheDocument()
      expect(within(banner!).getByText(named)).toBeInTheDocument()
    }
  })

  it('renders sparse but valid provider payloads using safe defaults', async () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation((input) => {
      const url = String(input)
      if (url.includes('/metrics/mqtt')) return json({ points: [] })
      if (url.endsWith('/diag')) return json({ connection: { connected: true, servers: [] }, streams: [], kv_buckets: [] })
      if (url.endsWith('/metrics')) return json({
        consumer_pending_messages: 0,
        connack_rejected_by_reason: {}, suback_rejected_by_reason: {}, disconnects_sent_by_reason: {},
        uncurated: {}, uncurated_help: {},
      })
      if (url.endsWith('/pool')) return json({ size: 0, slots: [] })
      if (url.endsWith('/cluster')) return json({ available: true, cluster: { instances: [], hmac_failures: {} } })
      if (url.endsWith('/license')) return json({
        available: true, status: 'grace', max_connections: 0, max_qos: 0,
        connections_local: 0, connections_global: 0, instances: 0, grace_days: 0,
        capacity_clamped: false, block_confirmed: true, degraded: false,
      })
      if (url.endsWith('/diag/config')) return json({ config: null })
      if (url.endsWith('/readyz')) return json({})
      return json({}, 404)
    })

    renderPage('viewer')
    expect(await screen.findByText(/JetStream unavailable/)).toBeInTheDocument()
    expect(screen.getAllByText('No').length).toBeGreaterThan(0)

    fireEvent.click(screen.getByRole('button', { name: 'Metrics' }))
    expect(await screen.findByText('Connections (established MQTT)')).toBeInTheDocument()
    expect(screen.queryByText('CONNACK Rejections by Reason Code')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Connection Pool' }))
    expect(await screen.findByText('Subscription Distribution')).toBeInTheDocument()
    expect(screen.getByText('None')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cluster' }))
    expect(await screen.findByText(/No HMAC failures recorded/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'License' }))
    expect(await screen.findByText(/License in grace period/)).toBeInTheDocument()
    expect(screen.getByText('License block confirmed.')).toBeInTheDocument()
    expect(screen.getByText('Unlimited')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Config' }))
    expect(await screen.findByText('Running Configuration')).toBeInTheDocument()
  })
})
