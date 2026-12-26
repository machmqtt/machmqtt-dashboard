package collector

import "time"

// MQTTBridgeStatus is the aggregated status of one MQTT bridge instance.
// Ready, Draining, JetStreamDegraded and Fenced are mutually exclusive: they mirror the
// bridge's /readyz status string, which reports exactly one state per response.
// A bridge that answers /readyz at all is reachable, whatever the state — only a
// transport failure or an unexpected HTTP status sets Error.
type MQTTBridgeStatus struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Ready    bool   `json:"ready"`
	Draining bool   `json:"draining"`
	// JetStreamDegraded is the bridge's "jetstream-degraded" readyz state: MQTT
	// service is up but JetStream is currently unavailable, so QoS 1/2
	// persistence is affected. Both ingestion paths observe it — the poll path
	// from /readyz, the push path from the envelope's ready_state.
	//
	// This is the bridge's displayed state and is the field to read for it. The
	// broker also reports a jetstream_degraded METRIC on its snapshot, mirrored
	// as MQTTMetrics.JetStreamDegraded (int64, not bool); that one is a metric
	// sampled with the rest, not the readiness the UI badges.
	JetStreamDegraded bool `json:"jetstream_degraded"`
	// Fenced is the bridge's "fenced" readyz state: cut off from the other
	// instances, it has closed its clients and refuses new ones. Seen mostly by
	// polling, for a bridge without NATS cannot push.
	Fenced           bool          `json:"fenced"`
	Connections      int           `json:"connections"`
	NATSConnected    bool          `json:"nats_connected"`
	ConnzAvailable   bool          `json:"connz_available"`
	TotalConnections int64         `json:"total_connections"`
	NATS             *MQTTNATSDiag `json:"nats,omitempty"`
	Connz            *MQTTConnz    `json:"connz,omitempty"`
	Pool             *MQTTPool     `json:"pool,omitempty"`
	Metrics          *MQTTMetrics  `json:"metrics,omitempty"`
	Error            string        `json:"error,omitempty"`
}

// MQTTMetrics holds parsed Prometheus metrics from the bridge /metrics endpoint.
// JSON tags on existing fields are intentionally unchanged; UI and SQLite depend on them.
// ConsumerPendingMessages is initialised to -1 by the parser; -1 means the metric
// was absent (JetStream unavailable), 0 means the stream is present but empty.
//
// This struct mirrors machmqtt's connector/metrics.Snapshot, the single source for
// both the HTTP /metrics core and the NATS push payload, so push and poll cannot
// drift. The json tags here are an exact mirror of that Snapshot's tags — the
// pool/reactor backpressure families (machmqtt_pool_buffered_bytes,
// machmqtt_reactor_task_queue_depth, machmqtt_pool_slot_buffered_bytes, …) now
// arrive on BOTH paths: they live on the broker's Snapshot, so the push payload
// carries them as nested objects and the Prometheus exposition renders them from
// the same capture.
type MQTTMetrics struct {
	// --- Connections (established MQTT, post-CONNECT) ---
	// These count connections that completed the MQTT CONNECT handshake.
	// Pre-CONNECT transport sockets (e.g. load-balancer TCP probes) are NOT
	// counted here — see Sockets* below.
	ConnectionsActive int64 `json:"connections_active"`
	ConnectionsTotal  int64 `json:"connections_total"`
	// ConnectionsMax is the high-water mark of ConnectionsActive since broker start.
	ConnectionsMax      int64 `json:"connections_max"`
	ConnectionsRejected int64 `json:"connections_rejected"`
	WSConnectionsActive int64 `json:"ws_connections_active"`
	WSConnectionsTotal  int64 `json:"ws_connections_total"`

	// --- Sockets (raw transport accepts, pre-CONNECT) ---
	// These count every accepted transport socket including non-MQTT probes, and
	// SocketsOpen is the value enforced against mqtt.max_connections.
	SocketsOpen       int64 `json:"sockets_open"`
	SocketsAccepted   int64 `json:"sockets_accepted"`
	WSSocketsOpen     int64 `json:"ws_sockets_open"`
	WSSocketsAccepted int64 `json:"ws_sockets_accepted"`
	// MaxConnections is the configured mqtt.max_connections ceiling that
	// SocketsOpen is enforced against — the denominator for a headroom ratio.
	// The broker exposed the numerator only until machmqtt#192, so proximity to
	// the limit was invisible until it was breached. Live value, tracks a reload.
	MaxConnections int64 `json:"max_connections"`

	// Connection rejections broken out by remediation path
	// (machmqtt_connections_rejected_by_reason_total{reason=...}).
	RejectedMaxConns int64 `json:"rejected_max_conns"`
	// RejectedMemBudget is NOT part of the ConnectionsRejected umbrella above:
	// the broker sums only the other eight reasons into
	// machmqtt_connections_rejected_total, so this one must be read separately.
	RejectedMemBudget int64 `json:"rejected_mem_budget"`
	RejectedLicense   int64 `json:"rejected_license"`
	// RejectedSessionIdentity counts CONNECTs refused with 0x87 because the
	// session belongs to another login (auth.bind_session_to_identity). Not part
	// of the umbrella either. A pointer: an older broker does not check.
	RejectedSessionIdentity *int64 `json:"rejected_session_identity,omitempty"`
	RejectedPerIPConns      int64  `json:"rejected_per_ip_conns"`
	RejectedPerIPAccept     int64  `json:"rejected_per_ip_accept"`
	RejectedPoolFull        int64  `json:"rejected_pool_full"`
	RejectedConnectTimeout  int64  `json:"rejected_connect_timeout"`
	RejectedAuthTimeout     int64  `json:"rejected_auth_timeout"`
	RejectedWorkerPool      int64  `json:"rejected_worker_pool"`

	// Dispatch-pool saturation (machmqtt_dispatch_slots_active{pool=...}).
	// At the pool size a v1.2+ broker pauses Accept() (arrivals queue in the kernel
	// backlog); older brokers reject them as pool_full instead.
	DispatchSlotsTLS int64 `json:"dispatch_slots_tls"`
	DispatchSlotsWS  int64 `json:"dispatch_slots_ws"`

	// --- Authentication ---
	AuthSuccess             int64 `json:"auth_success"`
	AuthFailure             int64 `json:"auth_failure"` // sum of all reasons
	AuthFailBadCreds        int64 `json:"auth_fail_bad_credentials"`
	AuthFailEnhanced        int64 `json:"auth_fail_enhanced"`
	AuthFailLocked          int64 `json:"auth_fail_locked"`
	AuthFailOther           int64 `json:"auth_fail_other"`
	AuthFailLicense         int64 `json:"auth_fail_license"`
	AuthFailTokenExpired    int64 `json:"auth_fail_token_expired"`
	AuthFailBadSignature    int64 `json:"auth_fail_bad_signature"`
	AuthFailClaimMismatch   int64 `json:"auth_fail_claim_mismatch"`
	AuthFailTokenRevoked    int64 `json:"auth_fail_token_revoked"`
	AuthFailJWKSUnavailable int64 `json:"auth_fail_jwks_unavailable"`
	// AuthFailWebhookDenied/Unavailable are only non-zero when auth.type is http.
	AuthFailWebhookDenied      int64 `json:"auth_fail_webhook_denied"`
	AuthFailWebhookUnavailable int64 `json:"auth_fail_webhook_unavailable"`
	ScramSessionsActive        int64 `json:"scram_sessions_active"`
	// ScramSessionsRefused counts SCRAM exchanges refused with CONNACK 0x89
	// because the session table (auth.scram_max_sessions) was full. Expected
	// zero: sustained growth means a flood of half-open exchanges or a cap below
	// mqtt.max_connections. A pointer: a broker without the counter must stay nil
	// rather than read as a healthy 0.
	ScramSessionsRefused *int64 `json:"scram_sessions_refused,omitempty"`
	// AuthFailNoTopicClaims counts OAuth2 tokens refused because they list no
	// topics and auth.oauth2.default_acl is deny. Already part of AuthFailure.
	AuthFailNoTopicClaims *int64 `json:"auth_fail_no_topic_claims,omitempty"`
	// AuthFailRefusedNoError counts clients an authenticator refused without
	// returning an error; no built-in one does. Already part of AuthFailure.
	AuthFailRefusedNoError *int64 `json:"auth_fail_refused_without_error,omitempty"`
	// AuthFailureTrackerEntries is the live entry count of the bounded
	// credential-lockout tracker; a value pinned at the configured cap means
	// eviction pressure, not merely activity.
	AuthFailureTrackerEntries int64 `json:"auth_failure_tracker_entries"`

	// --- Auth webhook (auth.type "http"; zero for other auth types) ---
	AuthWebhookRequests          int64 `json:"auth_webhook_requests"`
	AuthWebhookTransportFailures int64 `json:"auth_webhook_transport_failures"`
	AuthWebhookInflightRejected  int64 `json:"auth_webhook_inflight_rejected"`

	// --- Per-client NATS enforcement (OAuth2 CONNECT flow) ---
	NATSEnforcementFallback int64 `json:"nats_enforcement_fallback"`
	NATSEnforcementDenied   int64 `json:"nats_enforcement_denied"`
	// PerClientNATSConnClosed counts connected clients the broker disconnected
	// with 0x89 because their own per-client NATS connection reached terminal
	// CLOSED (credential revoked, or per_client_jwt_expiry 0 and the connection
	// dropped). Counter; the client reconnects with a fresh connection.
	PerClientNATSConnClosed int64 `json:"per_client_nats_conn_closed"`

	// --- OAuth2 revoked-token list (JTI denylist) ---
	// JTIDenyActive is 1 when the broker expects a revoked-token store (OAuth2
	// with JetStream not disabled) and 0 when revocation is off by configuration.
	// JTIDenySynced is 1 once that list has loaded, and ALWAYS 1 without OAuth2.
	// Read them together: JTIDenyActive 1 with JTIDenySynced 0 means the broker is
	// serving without revocation, so previously revoked tokens are accepted until
	// the list loads. JTIDenySynced 0 with JTIDenyActive 0 is configuration, not a
	// fault.
	// Both are pointers, like NATSServerVersionSupported: a broker before v1.2.1
	// never reports them, and nil must stay distinguishable from a reported 0
	// ("serving without revocation") so a mixed fleet is not painted as faulty.
	JTIDenyEntries int64  `json:"jti_denylist_entries"`
	JTIDenySynced  *int64 `json:"jti_denylist_synced,omitempty"`
	JTIDenyActive  *int64 `json:"jti_denylist_active,omitempty"`
	// JTIDenyMalformed counts bucket entries ignored because the value was not a
	// Unix time; non-zero means something other than the broker wrote to the
	// bucket. JTIDenySweepFailures counts expired entries the sweep could not
	// delete: the list stays correct and only the bucket grows.
	JTIDenyMalformed     int64 `json:"jti_denylist_malformed"`
	JTIDenySweepFailures int64 `json:"jti_denylist_sweep_failures"`
	// MetricUnknownReason counts Record calls whose reason matched no known
	// value, so the counter they were meant for did not move. Expected zero;
	// non-zero is a broker bug.
	MetricUnknownReason int64 `json:"metric_unknown_reason"`
	// LicenseCapabilityLapsed maps clustering, per_client_jwt and audit_file to 1
	// while that capability keeps running although the current licence no longer
	// grants it. The broker drops it at the next restart; renewing the licence
	// clears it. Always carries every capability on a broker that emits it.
	LicenseCapabilityLapsed map[string]int64 `json:"license_capability_lapsed,omitempty"`
	// WillRestore maps fired, rearmed, owner_live, owner_undetermined and
	// not_claimed to the stored wills this broker instance's restore passes (at
	// start-up, and when an instance is found dead) handled that way.
	// owner_undetermined means a due will is left unpublished because its owner
	// could not be asked; not_claimed means another instance published it or the
	// client reconnected, in a pass or when a re-armed timer fired, and is
	// expected when several instances start together. The outcomes are not a
	// partition: a rearmed will can later also count as not_claimed. Always
	// carries every outcome on a broker that emits it; nil on one before v1.2.1,
	// which must not read as 0.
	WillRestore map[string]int64 `json:"will_restore,omitempty"`

	// --- License feature-gate rejections ---
	LicenseRejectedAuthMethod    int64 `json:"license_rejected_auth_method"`
	LicenseRejectedRetain        int64 `json:"license_rejected_retain"`
	LicenseRejectedProxyProtocol int64 `json:"license_rejected_proxy_protocol"`

	// --- Client messages (MQTT client ↔ broker) ---
	MsgsRecvQoS0    int64 `json:"msgs_recv_qos0"`
	MsgsRecvQoS1    int64 `json:"msgs_recv_qos1"`
	MsgsRecvQoS2    int64 `json:"msgs_recv_qos2"`
	MsgsSentQoS0    int64 `json:"msgs_sent_qos0"`
	MsgsSentQoS1    int64 `json:"msgs_sent_qos1"`
	MsgsSentQoS2    int64 `json:"msgs_sent_qos2"`
	MsgsRedelivered int64 `json:"msgs_redelivered"`
	// MsgsRedeliverySuppressed counts AckWait redeliveries the broker withheld
	// from the wire because the message was still in flight on the same live
	// connection ([MQTT-4.4.0-1]'s MUST-NOT half). Counter: render as a rate.
	MsgsRedeliverySuppressed int64 `json:"msgs_redelivery_suppressed"`
	// MsgsDroppedBeforeConnack counts QoS 0 messages that reached a subscription
	// restored on session resume before its CONNACK was written and were dropped,
	// because nothing may precede the CONNACK ([MQTT-3.2.0-1]). Counter; expected
	// to be small.
	MsgsDroppedBeforeConnack int64 `json:"msgs_dropped_before_connack"`
	// MsgsRedeliveryForeignPacketID counts redeliveries deferred because the
	// message's original packet ID is owned by another in-flight message. Counter
	// and an anomaly: expected to be zero, so any non-zero value is a defect in
	// the broker's packet ID allocation.
	MsgsRedeliveryForeignPacketID int64 `json:"msgs_redelivery_foreign_packet_id"`
	// MsgsResumeMissing counts in-flight QoS 1/2 messages a resumed session could
	// not be sent again, so they are lost. MsgsResumeMissingUnproven counts those
	// that, after a crash, may already have been acknowledged.
	MsgsResumeMissing         *int64 `json:"msgs_resume_missing,omitempty"`
	MsgsResumeMissingUnproven *int64 `json:"msgs_resume_missing_unproven,omitempty"`
	// CompletedDeliveryRecords is a gauge: the records of completed QoS 1/2
	// deliveries held broker-wide, bounded by mqtt.max_completed_delivery_records.
	// CompletedDeliveryRecordsEvicted counts records dropped early because that
	// budget was full. Expected zero: once a record is gone, a JetStream
	// redelivery of its message is sent again as a new message, a duplicate a QoS 2
	// client cannot detect. Both are pointers: a broker before v1.2.1 has no ledger
	// and duplicates unconditionally, so an absent field must stay nil rather than
	// read as a healthy 0.
	CompletedDeliveryRecords        *int64 `json:"completed_delivery_records,omitempty"`
	CompletedDeliveryRecordsEvicted *int64 `json:"completed_delivery_records_evicted,omitempty"`
	// SharedMsgsReleased counts $share messages a member held unacknowledged when
	// its connection ended; each goes back to the group and reaches a member again
	// only after nats.consumer_ack_wait. Not an anomaly, but a sustained rate means
	// members disconnect while holding work. A pointer: a broker before v1.2.1 has
	// no such counter, so an absent field must stay nil rather than read as 0.
	SharedMsgsReleased *int64 `json:"shared_msgs_released,omitempty"`
	// SharedMsgsReturned counts $share messages a member's full send window kept
	// from being sent in time; each goes back to the group unsent. Not an anomaly,
	// but a sustained rate means members take less than they are given. A pointer
	// for the same reason as SharedMsgsReleased: brokers before v1.3.0 lack it.
	SharedMsgsReturned *int64 `json:"shared_msgs_returned,omitempty"`
	// RetainedDeliveryTruncated counts SUBSCRIBE filters whose retained matches
	// exceeded the per-subscribe cap — the subscriber received only the cap's
	// worth. Counter; any sustained rise means clients are silently missing
	// retained state.
	RetainedDeliveryTruncated int64 `json:"retained_delivery_truncated"`

	// --- Server messages (broker ↔ NATS) ---
	ServerPublishedQoS0 int64 `json:"server_published_qos0"`
	ServerPublishedQoS1 int64 `json:"server_published_qos1"`
	ServerPublishedQoS2 int64 `json:"server_published_qos2"`
	ServerConsumedQoS0  int64 `json:"server_consumed_qos0"`
	ServerConsumedQoS1  int64 `json:"server_consumed_qos1"`
	ServerConsumedQoS2  int64 `json:"server_consumed_qos2"`

	// --- Will (Last-Will-and-Testament) ---
	WillPublished           int64 `json:"will_published"`
	WillDroppedQueueFull    int64 `json:"will_dropped_queue_full"`
	WillDroppedPublishError int64 `json:"will_dropped_publish_error"`
	WillDroppedInvalidTopic int64 `json:"will_dropped_invalid_topic"`
	WillDroppedShutdown     int64 `json:"will_dropped_shutdown"`
	WillDroppedRetryFull    int64 `json:"will_dropped_retry_full"`
	WillSuppressedReconnect int64 `json:"will_suppressed_reconnected"`
	WillSuppressedShutdown  int64 `json:"will_suppressed_shutdown"`
	WillPending             int64 `json:"will_pending"`
	WillRetryPending        int64 `json:"will_retry_pending"`

	// --- Will / retain persistence failures ---
	// Non-zero WillPersistFailed* means a will's crash-durability write did not
	// land: it still fires from memory on this process, but is lost if the broker
	// crashes first. RetainPersistFailedPut means a retained message is served
	// from memory but is not durable; RetainPersistFailedDelete means a deleted
	// retained message's KV entry survives and resurrects on the next restart.
	WillPersistFailedWrite     int64 `json:"will_persist_failed_write"`
	WillPersistFailedQueueFull int64 `json:"will_persist_failed_queue_full"`
	RetainPersistFailedPut     int64 `json:"retain_persist_failed_put"`
	RetainPersistFailedDelete  int64 `json:"retain_persist_failed_delete"`
	// RetainedRefused counts retained messages the broker did not store because
	// a retained limit was reached. A pointer: an older broker does not report it.
	RetainedRefused *int64 `json:"retained_refused,omitempty"`

	// WillStaleClearAttempted / Skipped split machmqtt_will_stale_clear_total
	// by outcome ("issued" / "skipped"): stale-will clears the broker issued on
	// session resume vs ones it skipped as unnecessary. Counters.
	WillStaleClearAttempted int64 `json:"will_stale_clear_attempted"`
	WillStaleClearSkipped   int64 `json:"will_stale_clear_skipped"`

	// --- Protocol ops ---
	Subscribes         int64 `json:"subscribes"`
	Unsubscribes       int64 `json:"unsubscribes"`
	KeepaliveTimeouts  int64 `json:"keepalive_timeouts"`
	PingreqRateLimited int64 `json:"pingreq_rate_limited"`

	// --- NATS connection (link-level) ---
	NATSDisconnects  int64 `json:"nats_disconnects"`
	NATSReconnects   int64 `json:"nats_reconnects"`
	NATSSlowConsumer int64 `json:"nats_slow_consumer"`

	// --- Reliability ---
	PanicsRecovered int64 `json:"panics_recovered"`
	// HookPanics counts lifecycle-hook handler panics recovered by the hook
	// registry (the panicking handler counts as allow and the chain continues),
	// so non-zero means a registered hook handler is broken. HookVetoes counts
	// operations a hook deliberately denied — policy, not failure.
	HookPanics int64 `json:"hook_panics"`
	// SharedConsumerRecreated counts $share/ group durables the broker's periodic
	// probe found deleted and rebuilt. Each increment means at least one group
	// member had silently stopped taking its share, and that anything un-acked on
	// the deleted consumer is gone. ConsumerDeletedUnderConsume is the delivery
	// side of the same race (ConsumerDeleteRaces reports the bridge side): durable
	// consumers re-attach and resume, but a shared member does not, and un-acked
	// QoS 1/2 messages are unrecoverable either way.
	SharedConsumerRecreated     int64 `json:"shared_consumer_recreated"`
	ConsumerDeletedUnderConsume int64 `json:"consumer_deleted_under_consume"`
	// ReplaceOverlapDedupeOverflow counts messages delivered while a replacing
	// SUBSCRIBE's duplicate-suppression set was full, so a duplicate is possible
	// but nothing is lost. ReplaceOwedUnconfirmed counts core-push-to-durable
	// replaces whose wait for the old subscription to drain ended in a broker
	// panic, a possible loss under [MQTT-3.8.4-4]; a slow drain is not counted.
	// Pointers: a broker without the counters must stay nil rather than read as a
	// healthy 0.
	ReplaceOverlapDedupeOverflow *int64 `json:"replace_overlap_dedupe_overflow,omitempty"`
	ReplaceOwedUnconfirmed       *int64 `json:"replace_owed_unconfirmed,omitempty"`
	HookVetoes                   int64  `json:"hook_vetoes"`
	// SysTreePublished is zero when observability.sys_tree is disabled.
	// SysPublishBlocked counts client PUBLISH/will packets to a $SYS topic
	// refused by the spoof-block, so non-zero means a client is attempting to
	// forge the broker stat tree.
	SysTreePublished  int64 `json:"sys_tree_published"`
	SysPublishBlocked int64 `json:"sys_publish_blocked"`
	// PublishRefusedTopic counts client PUBLISHes rejected with 0x90 (Topic Name
	// invalid) because the topic, while well-formed MQTT, contains a character
	// the broker cannot map onto a NATS subject ('*', '>', space, DEL, control).
	PublishRefusedTopic int64 `json:"publish_refused_topic"`
	// TopicLevelsExceeded counts PUBLISH topics, SUBSCRIBE filters and Will
	// topics refused for exceeding mqtt.max_topic_levels. Those refusals also
	// increment PublishRefusedTopic / the 0x8F SUBACK reason, neither of which
	// says WHICH topic policy fired; this one does.
	TopicLevelsExceeded int64 `json:"topic_levels_exceeded"`
	// PublishRejectedState/PublishRejectedQoS* count PUBLISH packets rejected
	// because the connection was not in StateConnected when they arrived
	// (#160) — the same events, in two independent breakdowns rather than
	// one state-by-qos cross product. Neither breakdown has its own umbrella
	// series on the wire; PublishRejectedState is summed client-side from the
	// four per-state values. "other"/qos "3" are defensive catch-alls that
	// should read zero from a compliant client.
	PublishRejectedState               int64 `json:"publish_rejected_state"`
	PublishRejectedStateConnecting     int64 `json:"publish_rejected_state_connecting"`
	PublishRejectedStateAuthenticating int64 `json:"publish_rejected_state_authenticating"`
	PublishRejectedStateDisconnecting  int64 `json:"publish_rejected_state_disconnecting"`
	PublishRejectedStateClosed         int64 `json:"publish_rejected_state_closed"`
	PublishRejectedStateOther          int64 `json:"publish_rejected_state_other,omitempty"`
	PublishRejectedQoS0                int64 `json:"publish_rejected_qos0"`
	PublishRejectedQoS1                int64 `json:"publish_rejected_qos1"`
	PublishRejectedQoS2                int64 `json:"publish_rejected_qos2"`
	PublishRejectedQoS3                int64 `json:"publish_rejected_qos3,omitempty"`
	TLSHandshakeFailures               int64 `json:"tls_handshake_failures"`
	ProxyProtocolErrors                int64 `json:"proxy_protocol_errors"`
	WSUpgradeFailures                  int64 `json:"ws_upgrade_failures"`
	// WSProtocolViolations counts WebSocket framing-layer violations (RFC 6455);
	// the offending connection is closed, which is otherwise indistinguishable
	// from an ordinary disconnect.
	WSProtocolViolations int64 `json:"ws_protocol_violations"`
	FlowcontrolOverflow  int64 `json:"flowcontrol_overflow"`

	// --- Durability / DLQ ---
	// QoS2ServerPublishFailed is the PUBREL-stage forward-to-NATS failure only.
	// Store-time QoS 2 failures are counted elsewhere — transient ones in
	// ServerPublishFailedQoS2 and permanent ones in ServerPublishDropped — so
	// the two are distinct events, never the same increment seen twice.
	QoS2ServerPublishFailed int64 `json:"qos2_server_publish_failed"`
	QoS1ClientSendFailed    int64 `json:"qos1_client_send_failed"`
	QoS2ClientSendFailed    int64 `json:"qos2_client_send_failed"`
	// QoS2SyncPersistFailed counts qos2_sync_persist binding writes that failed;
	// the message was NOT sent, so there is no duplicate risk.
	QoS2SyncPersistFailed int64 `json:"qos2_sync_persist_failed"`
	// QoS2AwaitRelExpired counts inbound QoS 2 receive slots reclaimed because
	// PUBREL never arrived within mqtt.await_rel_timeout: a client abandoning
	// the flow after PUBREC, which would otherwise pin the slot for the life
	// of the connection.
	QoS2AwaitRelExpired  int64 `json:"qos2_await_rel_expired"`
	ServerPublishDropped int64 `json:"server_publish_dropped"`
	// ServerPublishFailedQoS* is the machmqtt_server_publish_failed_total{qos=...}
	// family: inbound PUBLISH that could not be stored/forwarded to NATS because
	// of a transient error, counted once per failed PUBLISH.
	ServerPublishFailedQoS0  int64 `json:"server_publish_failed_qos0"`
	ServerPublishFailedQoS1  int64 `json:"server_publish_failed_qos1"`
	ServerPublishFailedQoS2  int64 `json:"server_publish_failed_qos2"`
	QoS0MessagesShed         int64 `json:"qos0_messages_shed"`
	OversizedDropped         int64 `json:"oversized_dropped"`
	PublishOutageDisconnects int64 `json:"publish_outage_disconnects"`
	MessagesDeadLettered     int64 `json:"messages_dead_lettered"`
	// HandBacksAbandoned counts ended connections whose unsent deliveries could
	// not be returned to JetStream in time, so they arrive late and out of order.
	// A pointer: brokers before v1.3.0 lack it, and 0 would read as healthy.
	HandBacksAbandoned       *int64 `json:"delivery_handback_abandoned,omitempty"`
	PoisonMessagesTerminated int64  `json:"poison_messages_terminated"`
	DeadLetterWriteFailed    int64  `json:"dead_letter_write_failed"`
	OutboundQueueDropped     int64  `json:"outbound_queue_dropped"`
	// OutboundControlReserveUsed counts replies the broker had to queue from the
	// fixed control reserve because a client's data queue was full. Non-zero means
	// a client is draining slowly, not necessarily that it stopped: a slow but
	// live client uses the reserve too. A pointer: a broker without the counter
	// must stay nil rather than read as a healthy 0.
	OutboundControlReserveUsed *int64 `json:"outbound_control_reserve_used,omitempty"`
	OutboundEvictions          int64  `json:"outbound_evictions"`
	// OutboundStallEvictions counts connections evicted because their outbound
	// buffer stayed non-empty-and-undrainable past mqtt.write_timeout (a stuck
	// slow consumer); OutboundStalledConns is the gauge of connections currently
	// in that write-backpressure state.
	OutboundStallEvictions int64 `json:"outbound_stall_evictions"`
	OutboundStalledConns   int64 `json:"outbound_stalled_conns"`
	// OutboundOverCeilingSweeps counts outbound sweeps that saw the broker-wide
	// total above mqtt.max_total_outbound_bytes; OutboundEvictNoCandidateSweeps
	// is the subset that found nothing eligible to evict (a connection
	// qualifies only if its queue was non-empty in the previous sweep too).
	// Both rising while OutboundEvictions stays flat means the ceiling is being
	// crossed and the backstop cannot act.
	OutboundOverCeilingSweeps      int64 `json:"outbound_over_ceiling_sweeps"`
	OutboundEvictNoCandidateSweeps int64 `json:"outbound_evict_no_candidate_sweeps"`
	RetainVerifyFailures           int64 `json:"retained_verify_failures"`
	// WillVerifyFailures counts pending-will entries skipped because their
	// envelope did not verify (unsigned legacy record, client-id/key mismatch, or
	// HMAC mismatch). Those wills are NOT fired.
	WillVerifyFailures int64 `json:"will_verify_failures"`
	// SessionVerifyFailures counts session KV entries that failed verification
	// (client-id/KV-key mismatch, HMAC mismatch, or — once enforcement is on — an
	// unsigned record) and were therefore treated as ABSENT: that client resumes
	// with Session Present=0 and its queued QoS 1/2 state is discarded. It stays
	// zero when no cluster HMAC key is configured, because verification is then
	// skipped entirely, so a flat zero is NOT evidence records are being verified.
	SessionVerifyFailures int64 `json:"session_verify_failures"`
	// SessionUnsignedAccepted counts unsigned session records accepted during the
	// signing grace window. It is the gate for enabling signing enforcement: turn
	// that on only once this has reached and HELD zero fleet-wide. A zero here is
	// ambiguous on its own — it also reads zero with no key configured, and with
	// enforcement already on — which is what the two gauges below disambiguate.
	SessionUnsignedAccepted int64 `json:"session_unsigned_accepted"`
	// SessionSigningKeyPresent (a key is configured) and SessionSigningRequired
	// (enforcement is on) are 0/1 and exist only to tell those three readings
	// apart. Neither exposes the key itself.
	SessionSigningKeyPresent int64 `json:"session_signing_key_present"`
	SessionSigningRequired   int64 `json:"session_signing_required"`
	// SubscribeFlushFailures counts subscriptions whose registration with the
	// NATS server was unconfirmed when SUBACK was sent, so messages published
	// before the reconnect replay are not delivered and no error reaches the
	// client.
	SubscribeFlushFailures int64 `json:"subscribe_flush_failures"`

	// --- Capacity & memory gauges ---
	RetainedMessages    int64 `json:"retained_messages"`
	InflightOutMessages int64 `json:"inflight_out_messages"`
	// PacketIDsReserved is the Packet Identifiers connected clients cannot use
	// while an earlier QoS 2 exchange is incomplete. A pointer: brokers before
	// v1.3.0 lack it.
	PacketIDsReserved   *int64 `json:"packet_ids_reserved,omitempty"`
	SubscriptionsActive int64  `json:"subscriptions_active"`
	OutboundBytes       int64  `json:"outbound_bytes"`
	// InboundBytes is machmqtt_bytes_received_total: cumulative application
	// PUBLISH payload bytes received from clients.
	InboundBytes int64 `json:"inbound_bytes"`
	// BytesSent is machmqtt_bytes_sent_total, the outbound counterpart of
	// InboundBytes: cumulative MQTT protocol bytes sent to clients, measured
	// before TLS encryption and WebSocket framing. It is NOT OutboundBytes above,
	// which is the current write-queue backlog gauge. The asymmetric tag pair
	// (inbound_bytes / bytes_sent) is deliberate on the broker side.
	BytesSent int64 `json:"bytes_sent"`

	// --- Bridge / pool health ---
	PoolSlotConnected                   int64 `json:"pool_slot_connected"`
	PoolSlotRebuilds                    int64 `json:"pool_slot_rebuilds"`
	BridgePrimaryRebuilds               int64 `json:"bridge_primary_rebuilds"`
	BridgeRebuildsDegraded              int64 `json:"bridge_rebuilds_degraded"`
	BridgeConsumerReattached            int64 `json:"bridge_consumer_reattached"`
	BridgeConsumerForceDisconnected     int64 `json:"bridge_consumer_force_disconnected"`
	BridgeConsumerPushForceDisconnected int64 `json:"bridge_consumer_push_force_disconnected"`
	// Planned disconnects that move shared subscriptions from the core queue
	// group to the group's consumer. A pointer, as are the other fields a newer
	// broker added: absent must not read as 0.
	BridgeConsumerCoreSharedForceDisconnected *int64 `json:"bridge_consumer_core_shared_force_disconnected,omitempty"`

	// --- Throttling & ACL ---
	AggregatePublishLimit     int64 `json:"aggregate_publish_limit_msgs_per_sec"`
	PublishThrottledPerClient int64 `json:"publish_throttled_per_client"`
	PublishThrottledAggregate int64 `json:"publish_throttled_aggregate"`
	ACLDeniedPublish          int64 `json:"acl_denied_publish"`
	ACLDeniedSubscribe        int64 `json:"acl_denied_subscribe"`

	// --- Cluster counters (emitted on /metrics only when clustering is enabled) ---
	ClusterInspectTimeouts   int64 `json:"cluster_inspect_timeouts"`
	ClusterTakeoverDropped   int64 `json:"cluster_takeover_dropped"`
	ClusterTakeoverOrderSkew int64 `json:"cluster_takeover_order_skew"`
	// ClusterTakeoverReleaseTimeouts counts takeovers that went ahead without the
	// old owner confirming it had saved the session, so the resumed state may
	// lack its latest changes. Expected zero.
	ClusterTakeoverReleaseTimeouts *int64 `json:"cluster_takeover_release_timeouts,omitempty"`
	// ClusterHeartbeatPublishFailures counts cluster heartbeat publishes that
	// errored; while it rises, peers evict this instance from their peer tables
	// and cluster-wide operations skip it.
	ClusterHeartbeatPublishFailures int64 `json:"cluster_heartbeat_publish_failures,omitempty"`

	// --- Session-ownership lease (epoch-fenced cluster takeover) ---
	// Also emitted only when clustering is enabled, except SessionFencingRejected
	// which is server-sourced from s.sessions and always present (zero when no
	// fencing has occurred, which is the case outside a cluster).
	ClusterLeaseAcquired     int64 `json:"cluster_lease_acquired"`
	ClusterLeaseTransferred  int64 `json:"cluster_lease_transferred"`
	ClusterLeaseReclaimed    int64 `json:"cluster_lease_reclaimed"`
	ClusterLeaseConflicts    int64 `json:"cluster_lease_conflicts"`
	ClusterLeaseWatcherKicks int64 `json:"cluster_lease_watcher_kicks"`
	// ClusterLeaseRevisionRegressions counts lease acquisitions observed at a KV
	// revision below one already cached. Any non-zero value means epoch ordering
	// can no longer fence a stale owner on that instance.
	ClusterLeaseRevisionRegressions int64 `json:"cluster_lease_revision_regressions"`
	ClusterLeaseReleaseFailed       int64 `json:"cluster_lease_release_failed"`
	ClusterOwnedLeases              int64 `json:"cluster_owned_leases"`
	// SessionFencingRejected counts dirty-session KV writes dropped because the
	// session was fenced (deposed by a higher-epoch lease owner elsewhere in the
	// cluster); each increment is a clobber the fence prevented, not a failure.
	SessionFencingRejected int64 `json:"session_fencing_rejected"`

	// --- Queue backpressure ---
	WorkerPoolQueueDepth int64 `json:"worker_pool_queue_depth"`
	OpQueueDepth         int64 `json:"op_queue_depth"`
	OpQueueBytes         int64 `json:"op_queue_bytes"`
	OpSuspendedConns     int64 `json:"op_suspended_conns"`
	// OpShedQoS0* count QoS 0 PUBLISHes shed by the INBOUND op queue, by which
	// cap fired: PerConnBytes is one connection's own byte cap
	// (mqtt.max_op_queue_bytes), so it names the client responsible; TotalBytes is
	// the broker-wide ceiling (mqtt.max_total_op_queue_bytes), which penalises
	// whichever connection publishes next rather than the one at fault; Depth is
	// the entry backstop firing before either byte cap, expected only with small
	// payloads. Shedding QoS 0 is spec-legal and is what keeps the reactor loop
	// off a wedged NATS write.
	OpShedQoS0PerConnBytes int64 `json:"op_shed_qos0_per_conn_bytes"`
	OpShedQoS0TotalBytes   int64 `json:"op_shed_qos0_total_bytes"`
	OpShedQoS0Depth        int64 `json:"op_shed_qos0_depth"`
	// OpDispatchMessages divided by OpDispatchBatches is the average QoS 0 batch
	// size, and THE RATIO IS THE SIGNAL: 1.0 means batching never engaged, which
	// by throughput alone is indistinguishable from batching not helping.
	OpDispatchBatches  int64 `json:"op_dispatch_batches"`
	OpDispatchMessages int64 `json:"op_dispatch_messages"`
	// OpSuspendEvents counts read-suspension EPISODES. It pairs with the
	// OpSuspendedConns gauge above, which cannot distinguish rapid flapping from a
	// sustained stall because an episode contained between two scrapes never
	// appears in it.
	OpSuspendEvents  int64 `json:"op_suspend_events"`
	OpPoolQueueDepth int64 `json:"op_pool_queue_depth"`
	OpPoolRejected   int64 `json:"op_pool_rejected"`
	// The subscription workers, the other pools' rejections and the consumer
	// changes given up on. Pointers: an older broker does not report them.
	SlowOpPoolQueueDepth       *int64 `json:"slow_op_pool_queue_depth,omitempty"`
	SlowOpPoolBusy             *int64 `json:"slow_op_pool_busy_workers,omitempty"`
	SlowOpPoolWorkers          *int64 `json:"slow_op_pool_workers,omitempty"`
	SlowOpPoolRejected         *int64 `json:"slow_op_pool_rejected,omitempty"`
	ReAuthPoolRejected         *int64 `json:"reauth_pool_rejected,omitempty"`
	ConsumerChangeWaitsGivenUp *int64 `json:"consumer_change_waits_given_up,omitempty"`
	ConsumerDeletesUntracked   *int64 `json:"consumer_deletes_untracked,omitempty"`
	ConsumerDeletesGivenUp     *int64 `json:"consumer_deletes_given_up,omitempty"`
	// OpQueueDropped* count queued-but-not-yet-processed ops discarded
	// wholesale by dropOpQueue, labelled by why (#160). reason=close_race is
	// the message-loss defect: a batch still queued behind an in-flight op
	// when the connection flips to Disconnecting/Closed — no per-message
	// rejection, no ack. The others are narrower shedding already visible
	// elsewhere (pool_full pairs with OpPoolRejected above). No umbrella
	// series on the wire; OpQueueDropped is summed client-side.
	OpQueueDropped             int64 `json:"op_queue_dropped"`
	OpQueueDroppedPoolFull     int64 `json:"op_queue_dropped_pool_full"`
	OpQueueDroppedHandlerError int64 `json:"op_queue_dropped_handler_error"`
	OpQueueDroppedSlotClosed   int64 `json:"op_queue_dropped_slot_closed"`
	OpQueueDroppedCloseRace    int64 `json:"op_queue_dropped_close_race"`
	OpQueueDroppedWorkerAbort  int64 `json:"op_queue_dropped_worker_abort"`
	// DrainAckUnwritable counts acks that could not be written to a draining
	// connection during the #160 accepted-work drain. Counter.
	DrainAckUnwritable  int64 `json:"drain_ack_unwritable"`
	OpQueueDroppedOther int64 `json:"op_queue_dropped_other,omitempty"`

	// --- Session / consumer persistence ---
	ConsumerSeqMapEntries  int64 `json:"consumer_seq_map_entries"`
	ConsumerDeletesDropped int64 `json:"consumer_deletes_dropped"`
	ConsumerDeleteRaces    int64 `json:"consumer_delete_races"`
	// LegacyNamedConsumers is a gauge, not a counter: durable consumers still
	// carrying the pre-1.2.0 derived name. It should fall to zero as persistent
	// sessions reconnect after an upgrade, so a floor that never clears means
	// those sessions are not coming back or their consumers were orphaned.
	LegacyNamedConsumers int64 `json:"legacy_named_consumers"`
	// SharedGroupConsumers is the group consumers this instance believes exist,
	// SharedGroupLimit nats.max_shared_groups as applied, SharedGroupsRefused the
	// SUBSCRIBE filters refused with 0x97 at that limit. Pointers: an older broker
	// has no limit, which must not read as a limit of 0.
	SharedGroupConsumers *int64 `json:"shared_group_consumers,omitempty"`
	SharedGroupLimit     *int64 `json:"shared_group_limit,omitempty"`
	SharedGroupsRefused  *int64 `json:"shared_groups_refused,omitempty"`
	// JetStreamAPIErrors / JetStreamAPIRequests are the JetStream ACCOUNT's
	// cumulative totals as the NATS server reports them — account-wide rather than
	// this instance's own, and gauges holding a cumulative total, so they must not
	// be rate()d. Refreshed every 30s by the bridge health probe. Read the pair as
	// a ratio and watch the LEVEL: a non-zero error baseline is normal, since the
	// broker's startup stream-existence check 404s by design.
	//
	// The request side was machmqtt_jetstream_api_total until the broker renamed
	// it to machmqtt_jetstream_api_requests: the _total suffix falsely implied
	// Prometheus counter semantics for a gauge. The old name is no longer emitted.
	JetStreamAPIErrors              int64 `json:"jetstream_api_errors"`
	JetStreamAPIRequests            int64 `json:"jetstream_api_requests"`
	JetStreamHealthProbeFailures    int64 `json:"jetstream_health_probe_failures"`
	SessionDeletesDropped           int64 `json:"session_deletes_dropped"`
	SessionPersistFailedWriteFailed int64 `json:"session_persist_failed_write_failed"`
	SessionPersistFailedQueueFull   int64 `json:"session_persist_failed_queue_full"`
	// SessionPersistPanics counts write-behind flushes that panicked and were
	// recovered per-session; it arrives under the same
	// machmqtt_session_persist_failed_total family with reason="panic".
	SessionPersistPanics int64 `json:"session_persist_panics"`
	// SessionPersistFailedBeforeAck counts SUBSCRIBE/UNSUBSCRIBE acknowledged
	// before the change was saved, and SessionPersistHandoverLost sessions given
	// to another instance without their latest state stored. Both can lose a
	// session change and are expected zero.
	SessionPersistFailedBeforeAck *int64 `json:"session_persist_failed_before_ack,omitempty"`
	SessionPersistHandoverLost    *int64 `json:"session_persist_handover_lost,omitempty"`
	// SessionHandoverTeardownUnfinished counts sessions stored for a new owner
	// before their old connection finished closing; what it did after is lost.
	SessionHandoverTeardownUnfinished *int64 `json:"session_handover_teardown_unfinished,omitempty"`
	// SessionDiscardsOwed is a gauge of this instance's Clean Start discards
	// still waiting for JetStream; they are lost if it stops first. Refused
	// counts CONNECTs turned away because that backlog was full, Abandoned the
	// discards given up, leaving those sessions resumable.
	SessionDiscardsOwed      *int64 `json:"session_discards_owed,omitempty"`
	SessionDiscardsRefused   *int64 `json:"session_discards_refused,omitempty"`
	SessionDiscardsAbandoned *int64 `json:"session_discards_abandoned,omitempty"`
	// SessionOwnerUnknownRetries counts session writes queued again because the
	// lease could not be read; a retry, not a loss.
	SessionOwnerUnknownRetries *int64 `json:"session_owner_unknown_retries,omitempty"`
	// The SessionResume* counters are resumes turned away over the durable
	// consumer or the Packet Identifiers its QoS 2 deliveries hold;
	// ResumeReadFailures, by reason, those turned away because an unacknowledged
	// message could not be read back. The session is kept in both.
	SessionResumeConsumerUnread   *int64           `json:"session_resume_consumer_unread,omitempty"`
	SessionResumeBindingsUnread   *int64           `json:"session_resume_bindings_unread,omitempty"`
	SessionResumeConsumerAppeared *int64           `json:"session_resume_consumer_appeared,omitempty"`
	SessionResumeRestoreFailed    *int64           `json:"session_resume_restore_failed,omitempty"`
	ResumeReadFailures            map[string]int64 `json:"resume_read_failures,omitempty"`
	// SessionSweepExpired counts stored sessions this instance's sweeps
	// discarded, SessionSweepSkipped (by reason) those they left in place.
	// SessionSweepCompleted is not a count: it is the Unix time the fleet's last
	// completed sweep began. 0 means none yet, or that this instance takes no
	// part in the sweep or has not read the shared mark.
	SessionSweepExpired   *int64           `json:"session_sweep_expired,omitempty"`
	SessionSweepSkipped   map[string]int64 `json:"session_sweep_skipped,omitempty"`
	SessionSweepCompleted *int64           `json:"session_sweep_completed,omitempty"`
	// SharedGroupsEnded counts group consumers deleted with their last session,
	// SharedGroupsKept (by reason) checks that left the consumer.
	SharedGroupsEnded *int64           `json:"shared_groups_ended,omitempty"`
	SharedGroupsKept  map[string]int64 `json:"shared_groups_kept,omitempty"`
	// SessionQoS2PurgeFailures* count session-discard QoS 2 stream purges that
	// exhausted their retry budget, split by path. SyncConnect is the synchronous
	// clean-start path and the one with client impact: every increment is a
	// CONNECT refused with 0x88 (fail-closed), so a sustained rise means
	// clean-start CONNECTs are being rejected fleet-wide. AsyncDeath is the
	// background session-death path (expiry / SEI=0 disconnect) — log-only.
	SessionQoS2PurgeFailuresSyncConnect int64 `json:"session_qos2_purge_failures_sync_connect"`
	SessionQoS2PurgeFailuresAsyncDeath  int64 `json:"session_qos2_purge_failures_async_death"`

	// --- Reliability extras ---
	// CredentialExpiryDisconnects counts clients disconnected because their
	// authentication credential elapsed mid-session — distinct from a keepalive
	// timeout, and a spike means a broken token-refresh flow.
	CredentialExpiryDisconnects int64 `json:"credential_expiry_disconnects"`
	// MTLSIdentityFallback* count connections for which no certificate identity
	// could be used while mqtt.tls.identity_source was configured: refused under
	// auth.type none, otherwise the CONNECT-supplied username was used.
	// NoCert is the security-relevant case: no certificate identity was verified
	// at all.
	MTLSIdentityFallbackLicense int64 `json:"mtls_identity_fallback_license"`
	MTLSIdentityFallbackNoMatch int64 `json:"mtls_identity_fallback_no_match"`
	MTLSIdentityFallbackNoCert  int64 `json:"mtls_identity_fallback_no_cert"`
	// OTelHistogramSkewClamped counts OTLP exports whose histogram +Inf/_count
	// was clamped up to the observed bucket total; a steady rate is a renderer
	// bug rather than a benign sampling race.
	OTelHistogramSkewClamped int64 `json:"otel_histogram_skew_clamped"`
	TLSCertReloadFailures    int64 `json:"tls_cert_reload_failures"`
	OAuth2JWKSFetchFailures  int64 `json:"oauth2_jwks_fetch_failures"`
	// OAuth2TokenCacheEvictions counts token-cache entries evicted at capacity;
	// sustained growth means CONNECTs are paying full JWT verification cost.
	OAuth2TokenCacheEvictions int64 `json:"oauth2_token_cache_evictions"`
	// AuditWriteFailures counts audit records lost because the underlying writer
	// rejected the write (audit writes never surface errors otherwise) — a
	// non-zero value means audit records are being dropped (disk/path problem).
	AuditWriteFailures int64 `json:"audit_write_failures"`

	// --- Sparse hex-coded families, keyed by MQTT reason code (e.g. "0x88") ---
	// Only non-zero reason codes are emitted, so these are maps; nil when absent.
	ConnackRejectedByReason map[string]int64 `json:"connack_rejected_by_reason,omitempty"`
	// SubackRejectedByReason is counted per rejected topic filter, so one
	// SUBSCRIBE packet can contribute several increments.
	SubackRejectedByReason  map[string]int64 `json:"suback_rejected_by_reason,omitempty"`
	DisconnectsSentByReason map[string]int64 `json:"disconnects_sent_by_reason,omitempty"`

	// --- JetStream / consumer gauges ---
	// SubscribeConsumerFailures isolates the SUBACK 0x80s caused by a JetStream
	// consumer create/update failing from the policy rejections that share the
	// same reason code. SubscribeConsumerRetries counts the creates that failed
	// once and then succeeded — subscribes rescued rather than lost.
	SubscribeConsumerFailures int64 `json:"subscribe_consumer_failures"`
	SubscribeConsumerRetries  int64 `json:"subscribe_consumer_retries"`

	SessionWriteBehindDepth int64 `json:"session_write_behind_depth"`
	// ConsumerPendingMessages is -1 when JetStream is unavailable (metric absent).
	ConsumerPendingMessages int64 `json:"consumer_pending_messages"`
	// MsgStreamHeadroomBytes is the room left in the one stream every instance
	// shares, so it is never summed. Nil (scrape) or -1 (push) means no limit or
	// unknown; 0 means full.
	MsgStreamHeadroomBytes *int64 `json:"msg_stream_headroom_bytes,omitempty"`
	StalledConsumers       int64  `json:"stalled_consumers"`

	// --- Histograms: count + sum ---
	// Average latency = SumSeconds / Count (computed in UI).
	PublishLatencyCount               int64   `json:"publish_latency_count"`
	PublishLatencySumSeconds          float64 `json:"publish_latency_sum_seconds"`
	AuthDurationCount                 int64   `json:"auth_duration_count"`
	AuthDurationSumSeconds            float64 `json:"auth_duration_sum_seconds"`
	AuthWebhookDurationCount          int64   `json:"auth_webhook_duration_count"`
	AuthWebhookDurationSumSeconds     float64 `json:"auth_webhook_duration_sum_seconds"`
	JSPublishDurationCount            int64   `json:"jetstream_publish_duration_count"`
	JSPublishDurationSumSeconds       float64 `json:"jetstream_publish_duration_sum_seconds"`
	QoS2SyncPersistDurationCount      int64   `json:"qos2_sync_persist_duration_count"`
	QoS2SyncPersistDurationSumSeconds float64 `json:"qos2_sync_persist_duration_sum_seconds"`
	SubscribeDurationCount            int64   `json:"subscribe_duration_count"`
	SubscribeDurationSumSeconds       float64 `json:"subscribe_duration_sum_seconds"`
	DispatchWaitCount                 int64   `json:"dispatch_wait_count"`
	DispatchWaitSumSeconds            float64 `json:"dispatch_wait_sum_seconds"`
	TLSHandshakeDurationCount         int64   `json:"tls_handshake_duration_count"`
	TLSHandshakeDurationSumSeconds    float64 `json:"tls_handshake_duration_sum_seconds"`

	// --- Histogram buckets ---
	// RAW (non-cumulative) per-bucket observation counts, aligned with
	// MQTTHistogramBounds (see MQTTHistogramBuckets for how an older broker's
	// shorter layout is placed). The push payload carries these raw counts directly;
	// the Prometheus exposition renders them cumulatively, so the poll parser
	// differences the le= series back to raw. Observations above the last bound
	// appear only in the *Count total, so sum(buckets) <= Count by design.
	PublishLatencyBuckets          MQTTHistogramBuckets `json:"publish_latency_buckets"`
	AuthDurationBuckets            MQTTHistogramBuckets `json:"auth_duration_buckets"`
	AuthWebhookDurationBuckets     MQTTHistogramBuckets `json:"auth_webhook_duration_buckets"`
	JSPublishDurationBuckets       MQTTHistogramBuckets `json:"jetstream_publish_duration_buckets"`
	QoS2SyncPersistDurationBuckets MQTTHistogramBuckets `json:"qos2_sync_persist_duration_buckets"`
	SubscribeDurationBuckets       MQTTHistogramBuckets `json:"subscribe_duration_buckets"`
	DispatchWaitBuckets            MQTTHistogramBuckets `json:"dispatch_wait_buckets"`
	TLSHandshakeDurationBuckets    MQTTHistogramBuckets `json:"tls_handshake_duration_buckets"`

	// --- Process resources ---
	// ProcessOpenFDs over ProcessMaxFDs is descriptor headroom, and it must be
	// alerted on well before 1: exhaustion is abrupt and total (accept(2) starts
	// failing with EMFILE and the broker stops taking connections, with no gradual
	// degradation first). Open FDs should track SocketsOpen with a small constant
	// offset, so a gap that grows while SocketsOpen is flat is a descriptor leak
	// rather than load. ProcessMaxFDs is the effective in-process soft
	// RLIMIT_NOFILE, and 0 means unlimited. Either reads -1 when the value could
	// not be read — an instrument failure, not a count of zero.
	ProcessOpenFDs int64 `json:"process_open_fds"`
	ProcessMaxFDs  int64 `json:"process_max_fds"`

	// --- Go runtime ---
	GoGoroutines     int64 `json:"go_goroutines"`
	GoHeapInuseBytes int64 `json:"go_heap_inuse_bytes"`
	// GoAllocBytesTotal is cumulative and only ever rises. Read it as a rate
	// alongside GoHeapInuseBytes to separate the two memory problems neither
	// series can distinguish alone: a high allocation rate with a FLAT heap is
	// churn (a hot path allocating per message — fix the allocation site), while a
	// heap climbing without a matching allocation rate is retention (a leak — fix
	// whatever holds the reference). Sampled from the same 60s-cached ReadMemStats
	// as the other go_* series, so the finest meaningful window is a few minutes.
	GoAllocBytesTotal int64 `json:"go_alloc_bytes_total"`
	GoGCCycles        int64 `json:"go_gc_cycles"`
	GoGCPauseNsTotal  int64 `json:"go_gc_pause_ns_total"`

	// --- Instance identity ---
	// InstanceID is the value of the instance_id label from machmqtt_instance_info.
	// Empty string when the metric is absent (broker has no InstanceID configured).
	InstanceID string `json:"instance_id,omitempty"`

	// Drained is 1 when the instance is operator-drained (machmqtt_drained).
	Drained int64 `json:"drained"`

	// --- Sub-objects for the family-gated metric groups ---
	// Nil when the corresponding subsystem is not configured, exactly as the
	// broker gates them: the push payload omits the object, and the Prometheus
	// exposition omits the whole family, so the poll parser leaves the pointer
	// nil unless it saw at least one of that group's families.
	License *MQTTMetricsLicense `json:"license,omitempty"`
	Reactor *MQTTMetricsReactor `json:"reactor,omitempty"`
	Pool    *MQTTMetricsPool    `json:"pool,omitempty"`

	// ClusterHMACFailures carries the per-source HMAC verification failure
	// counters, sorted by source ID. Nil when clustering is off or no failures
	// have been seen.
	ClusterHMACFailures []MQTTHMACFailure `json:"cluster_hmac_failures,omitempty"`

	// Family gates. On the push path these arrive as booleans; on the poll path
	// they are inferred from the presence of the families each one gates, since
	// the broker exposes no metric line for the gate itself.
	AuthWebhookActive bool `json:"auth_webhook_active,omitempty"`
	// --- Bridge and JetStream state ---
	// StreamEnsureRetries counts stream ensures that failed once and succeeded on
	// a retry — each one a JetStream API reply that went missing while the server
	// did the work. StreamEnsureStalls is the leading indicator: it increments
	// when the stall watchdog fires even if the create then succeeds, so a
	// cluster starting to drop replies shows here before a restart actually fails.
	StreamEnsureRetries int64 `json:"stream_ensure_retries"`
	StreamEnsureStalls  int64 `json:"stream_ensure_stalls"`
	// NATSConnected and JetStreamDegraded are 0/1 state gauges, so zero is a
	// reported value and not an absent one. JetStreamDegraded is 1 when JetStream
	// is unhealthy WHILE the NATS socket is still up — the failure mode with no
	// other live signal, since the disconnect counters stay flat throughout it.
	//
	// These are metrics, distinct from the same-named readiness fields on
	// MQTTBridgeStatus: those come from /readyz on the poll path and the
	// envelope's ready_state on the push path, and remain the source for the
	// bridge's displayed state. See MQTTBridgeStatus.JetStreamDegraded.
	NATSConnected     int64 `json:"nats_connected"`
	JetStreamDegraded int64 `json:"jetstream_degraded"`
	// SelfFenced is 1 while this instance is fenced, SelfFences how often it has
	// been. Pointers: an older broker does not fence.
	SelfFenced *int64 `json:"self_fenced,omitempty"`
	SelfFences *int64 `json:"self_fence_total,omitempty"`
	// JetStreamRestartNeeded is 1 once NATS answers JetStream requests on a
	// broker that started without JetStream; QoS 1 and 2 and what depends on
	// them stay off until it restarts. A pointer: an older broker does not
	// report it.
	JetStreamRestartNeeded *int64 `json:"jetstream_restart_needed,omitempty"`
	// RetainedLoaded is 1 when nothing is left to load of the stored retained
	// messages, also on a broker that never had JetStream. While 0, a broker that is not
	// clustered does not send subscriptions the messages retained before it
	// started. A pointer: an older broker does not report it.
	RetainedLoaded *int64 `json:"retained_loaded,omitempty"`
	// JetStreamAvailable is a LIVE 0/1 gauge sampled from the bridge's current
	// handle on every scrape: 1 = the broker holds one, 0 = it does not, or
	// nats.jetstream is disabled (QoS 2 publishes and durable session writes
	// failing, and $share/ subscribers served by a group consumer receiving
	// nothing, QoS 0 included). An unhealthy JetStream behind a live handle shows
	// in JetStreamDegraded, not here.
	// State, not history — the historical counterpart is JetStreamTransitions.
	// Render as a level/state chip, never a rate.
	JetStreamAvailable int64 `json:"jetstream_available"`
	// NATSServerVersionSupported is a 0/1 gauge: 1 when the connected NATS server
	// meets the broker's minimum version. Startup refuses an older server, so 0
	// means the broker reconnected to one (a mixed cluster mid-rollback) and keeps
	// serving; a state chip, never a rate. A pointer because brokers before
	// v1.2.1 do not emit the family: nil is "not reported", which must never
	// render as the 0 that means Unsupported.
	NATSServerVersionSupported *int64 `json:"nats_server_version_supported,omitempty"`
	// NATSStreamMaxConsumers is each JetStream stream's MaxConsumers as NATS
	// reports it, keyed by stream. -1 and 0 both mean the stream sets no limit,
	// which on NATS Server 2.15 and later means the server's 1000-consumer default.
	NATSStreamMaxConsumers map[string]int64 `json:"nats_stream_max_consumers,omitempty"`
	// JetStreamTransitions is a monotonic counter of healthy<->degraded flips
	// since broker start. Counter: plot as a rate (flap detector); plotting the
	// raw level misleads.
	JetStreamTransitions int64 `json:"jetstream_transitions"`
	// ConsumersAwaitingReattach is how many clients have dead durable QoS 1/2
	// consumers pending re-attach after a degraded rebuild: non-zero means this
	// instance cannot deliver QoS 1/2 to that many sessions right now.
	// ReattachSweepDurationMs is integer MILLISECONDS (the broker keeps it an
	// int64 so the OTLP path can carry it), and reports the most recent sweep
	// only — rebuilds are rare, so the last one is the useful signal.
	ConsumersAwaitingReattach int64 `json:"consumers_awaiting_reattach"`
	ReattachSweepDurationMs   int64 `json:"reattach_sweep_duration_ms"`

	ClusterEnabled bool `json:"cluster_enabled,omitempty"`
	BridgeUp       bool `json:"bridge_up,omitempty"`
	SessionsUp     bool `json:"sessions_up,omitempty"`

	// --- Dashboard-local capture (NOT part of the broker snapshot mirror) ---
	// Uncurated holds broker metrics this build has no curated field for:
	// unknown machmqtt_* Prometheus families on the scrape path (keyed by the
	// series name including its label block) and unknown numeric top-level keys
	// in the pushed metrics object. A new broker metric is therefore visible —
	// raw, under its wire name — the moment the broker ships it, instead of
	// silently invisible until the next contract sync. The broker-side tag
	// parity check must treat these two fields as dashboard-local extras.
	Uncurated map[string]float64 `json:"uncurated,omitempty"`
	// UncuratedHelp carries the broker's own # HELP text for captured families
	// (scrape path only — the push payload has no help text), keyed by family
	// name without labels.
	UncuratedHelp map[string]string `json:"uncurated_help,omitempty"`
}

// MQTTHistogramBucketCount is the number of explicit histogram buckets every
// machmqtt latency histogram uses; MQTTHistogramBounds holds their upper bounds
// in seconds. The +Inf bucket is not stored — it equals the histogram's *Count.
const MQTTHistogramBucketCount = 10

// MQTTHistogramBounds are the upper bounds (seconds) of the explicit buckets, in
// ascending order, matching the broker's HistogramBounds(). The broker's
// TestDashboardMetricParity compares the two.
var MQTTHistogramBounds = [MQTTHistogramBucketCount]float64{
	0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.5, 1, 5,
}

// legacyHistogramBounds is the layout of brokers released before v1.2, which
// had no 25 ms bound (the broker added it as an exact p99 gate threshold). The
// push payload carries bucket arrays positionally with no bounds, so an array's
// length is the only thing that says which layout it is in.
var legacyHistogramBounds = [...]float64{0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5}

// MQTTHistogramBuckets holds raw per-bucket counts aligned with
// MQTTHistogramBounds, whichever broker layout they arrived in.
type MQTTHistogramBuckets [MQTTHistogramBucketCount]int64

// MQTTMetricsLicense is the license-manager gauge/counter group
// (machmqtt_license_*), absent entirely when no license manager is configured.
// It does not include the license feature-gate rejection counters, which are
// core metrics present in every deployment (LicenseRejected* above).
type MQTTMetricsLicense struct {
	Valid  int64 `json:"valid"`
	Status int64 `json:"status"`
	// HasExpiry is false for a license with no expiry, in which case
	// ExpiresTimestamp is absent and must not be read. On the poll path it is
	// inferred from the presence of machmqtt_license_expires_timestamp.
	HasExpiry        bool  `json:"has_expiry,omitempty"`
	ExpiresTimestamp int64 `json:"expires_timestamp,omitempty"`
	// ConnectionsLimit is 0 for unlimited.
	ConnectionsLimit  int64 `json:"connections_limit"`
	ConnectionsGlobal int64 `json:"connections_global"`
	MaxQoS            int64 `json:"max_qos"`
	Instances         int64 `json:"instances"`
	Degraded          int64 `json:"degraded"`
	BlockConfirmed    int64 `json:"block_confirmed"`
	// CapacityClamped is the operative alarm: new connections are being held at
	// ClampFloor.
	CapacityClamped          int64 `json:"capacity_clamped"`
	ClampFloor               int64 `json:"clamp_floor"`
	PeerDiscrepancy          int64 `json:"peer_discrepancy"`
	PermissionViolations     int64 `json:"permission_violations"`
	HeartbeatPublishFailures int64 `json:"heartbeat_publish_failures"`
}

// MQTTMetricsReactor is the I/O-reactor diagnostic group (machmqtt_reactor_*).
type MQTTMetricsReactor struct {
	TaskQueueDepth    int64 `json:"task_queue_depth"`
	TaskQueueDepthMax int64 `json:"task_queue_depth_max"`
	LoopPanics        int64 `json:"loop_panics"`
	// ReadContinuations counts reads deferred to a later event-loop pass because
	// the connection hit its per-call read budget. Non-zero is normal under load;
	// it is the read-fairness mechanism engaging.
	ReadContinuations int64 `json:"read_continuations"`
	WriteBackpressure int64 `json:"write_backpressure"`
	// FeedWriteOverflows counts TLS/WS connections torn down because their cipher
	// write buffer hit its hard cap; expect ~0.
	FeedWriteOverflows int64 `json:"feed_write_overflows"`
	// FeedReadOverflows counts TLS/WS connections torn down because their feed
	// read buffer hit its cap — a peer sending bytes the TLS/WS stack will not
	// consume. Expect ~0; any value is a broken or abusive client.
	FeedReadOverflows int64 `json:"feed_read_overflows"`
	// LoopDeaths counts event loops that exited permanently on a fatal poller
	// error; their connections are force-closed and new ones steered elsewhere.
	LoopDeaths int64 `json:"loop_deaths"`
	// RegisteredSlots is the connections currently registered with the reactor's
	// epoll loops. DIVERGENCE is the signal: it should track ConnectionsActive
	// closely, and a gap that persists after connections drain means slots are
	// outliving their connections, each one pinning a whole client object graph
	// the collector cannot reclaim. A steadily climbing gap under churn is a leak,
	// not load.
	RegisteredSlots int64 `json:"registered_slots"`
	// StaleEvents counts harvested epoll events discarded because the fd had been
	// reused by a different connection between the event firing and the loop
	// processing it. Each one PREVENTED a brand-new connection from being torn
	// down by its predecessor's hangup. Near-zero is normal; a sustained rise
	// means heavy off-loop closes racing accepts.
	StaleEvents int64 `json:"stale_events"`
}

// MQTTMetricsPool is the NATS connection-pool group (machmqtt_pool_*), including
// the pre-aggregated buffered-bytes gauges. A high BufferedBytesMax with an idle
// broker is the head-of-line signature: deliveries queued behind publishes on
// one slot's single TCP connection.
type MQTTMetricsPool struct {
	Size             int64                 `json:"size"`
	BufferedBytes    int64                 `json:"buffered_bytes"`
	BufferedBytesMax int64                 `json:"buffered_bytes_max"`
	Slots            []MQTTMetricsPoolSlot `json:"slots,omitempty"`
}

// MQTTMetricsPoolSlot is one NATS connection-pool slot's stats. OutMsgs/InMsgs
// are monotonic across slot rebuilds. This is the metrics-path per-slot view;
// MQTTPoolSlot is the richer /pool admin-endpoint view.
type MQTTMetricsPoolSlot struct {
	Slot          int64 `json:"slot"`
	BufferedBytes int64 `json:"buffered_bytes"`
	OutMsgs       int64 `json:"out_msgs"`
	InMsgs        int64 `json:"in_msgs"`
}

// MQTTHMACFailure is one source instance's cluster-HMAC verification failure
// count. Source IDs can embed client-derived strings, so on the poll path the
// label value arrives escaped and must be unescaped.
type MQTTHMACFailure struct {
	SourceInstanceID string `json:"source_instance_id"`
	Count            int64  `json:"count"`
}

// MQTTDiag mirrors the bridge /diag response.
type MQTTDiag struct {
	ConfigPath string `json:"config_path"`
	Version    string `json:"version,omitempty"`
	Config     any    `json:"config"` // raw JSON — too many fields to type
}

// MQTTLicense mirrors the bridge /license response.
type MQTTLicense struct {
	Status            string `json:"status"`
	LicenseID         string `json:"license_id,omitempty"`
	Company           string `json:"company,omitempty"`
	Contact           string `json:"contact,omitempty"`
	Email             string `json:"email,omitempty"`
	Kind              string `json:"kind,omitempty"`
	Tier              string `json:"tier,omitempty"`
	MaxConnections    int    `json:"max_connections"`
	MaxQoS            int    `json:"max_qos"`
	ConnectionsLocal  int64  `json:"connections_local"`
	ConnectionsGlobal int64  `json:"connections_global"`
	Instances         int    `json:"instances"`
	ExpiresAt         string `json:"expires_at,omitempty"`
	GraceDays         int    `json:"grace_days,omitempty"`
	Degraded          bool   `json:"degraded,omitempty"`

	// Degraded/clamped license state reported by the broker's /license endpoint.
	// CapacityClamped is the operative alarm; the reason strings are
	// human-readable evidence. All fields are omitempty, so they are absent
	// (zero/false) on brokers that do not report this state.
	DegradedReason  string `json:"degraded_reason,omitempty"`
	BlockConfirmed  bool   `json:"block_confirmed,omitempty"`
	BlockReason     string `json:"block_reason,omitempty"`
	CapacityClamped bool   `json:"capacity_clamped,omitempty"`
	ClampFloor      int    `json:"clamp_floor,omitempty"`
	PeerDiscrepancy bool   `json:"peer_discrepancy,omitempty"`

	// Fleet-tier rate ceilings (omitted when 0 / not a Fleet license).
	AggregateMsgsPerSec          int `json:"aggregate_msgs_per_sec,omitempty"`
	AggregateBurstMsgsPerSec     int `json:"aggregate_burst_msgs_per_sec,omitempty"`
	AggregateBurstWindowSec      int `json:"aggregate_burst_window_sec,omitempty"`
	MaxClientMsgsPerSec          int `json:"max_client_msgs_per_sec,omitempty"`
	EffectiveAggregateMsgsPerSec int `json:"effective_aggregate_msgs_per_sec"`
}

// MQTTReadyz mirrors the bridge /readyz response. The endpoint reports
// readiness only; it carries no connection count (that comes from the metrics
// snapshot in FetchStatus).
//
// Status is one of "ready" (HTTP 200), "draining", "jetstream-degraded",
// "fenced" or "not ready" (all HTTP 503) — the non-ready bodies are the state itself, so
// FetchReadyz decodes them instead of failing (see fetchAccepting).
type MQTTReadyz struct {
	Status        string `json:"status"`
	NATSConnected bool   `json:"nats_connected"`
	// JetStreamReady is only present on the "jetstream-degraded" body; it is
	// absent (and therefore false) on every other status, so never read it
	// without checking Status first.
	JetStreamReady bool `json:"jetstream_ready"`
}

// MQTTConnz mirrors the bridge /connz response.
type MQTTConnz struct {
	ServerID       string           `json:"server_id"`
	Now            time.Time        `json:"now"`
	NumConnections int              `json:"num_connections"`
	Total          int64            `json:"total"`
	Offset         int              `json:"offset"`
	Limit          int              `json:"limit"`
	Connections    []MQTTClientInfo `json:"connections"`
}

type MQTTClientInfo struct {
	CID            uint64    `json:"cid"`
	MQTTClient     string    `json:"mqtt_client"`
	Kind           string    `json:"kind"`
	Type           string    `json:"type"`
	IP             string    `json:"ip"`
	Port           int       `json:"port"`
	Start          time.Time `json:"start,omitempty"`
	LastActivity   time.Time `json:"last_activity,omitempty"`
	Uptime         string    `json:"uptime,omitempty"`
	Idle           string    `json:"idle,omitempty"`
	PendingBytes   int64     `json:"pending_bytes"`
	InMsgs         int64     `json:"in_msgs"`
	OutMsgs        int64     `json:"out_msgs"`
	InBytes        int64     `json:"in_bytes"`
	OutBytes       int64     `json:"out_bytes"`
	Subscriptions  int       `json:"subscriptions"`
	Lang           string    `json:"lang"`
	IsWebSocket    bool      `json:"is_websocket,omitempty"`
	CleanStart     bool      `json:"clean_start"`
	KeepAlive      int       `json:"keep_alive"`
	SessionExpiry  uint32    `json:"session_expiry_interval"`
	ReceiveMaximum int       `json:"receive_maximum"`
	InflightOut    int       `json:"inflight_out"`
	Username       string    `json:"username,omitempty"`
	State          string    `json:"state"`
	SlowConsumer   bool      `json:"slow_consumer,omitempty"`
}

// MQTTNATSDiag mirrors the bridge /diag/nats response.
type MQTTNATSDiag struct {
	Connection MQTTNATSConnection `json:"connection"`
	Account    *MQTTNATSAccount   `json:"account,omitempty"`
	Streams    []MQTTNATSStream   `json:"streams,omitempty"`
	KVBuckets  []MQTTNATSKVBucket `json:"kv_buckets,omitempty"`
}

type MQTTNATSConnection struct {
	Connected     bool     `json:"connected"`
	Reconnecting  bool     `json:"reconnecting"`
	Draining      bool     `json:"draining"`
	URL           string   `json:"url"`
	ServerID      string   `json:"server_id"`
	ServerName    string   `json:"server_name"`
	ServerVersion string   `json:"server_version"`
	ClusterName   string   `json:"cluster_name,omitempty"`
	Servers       []string `json:"servers"`
	MaxPayload    int64    `json:"max_payload"`
	Subscriptions int      `json:"subscriptions"`
	RTT           string   `json:"rtt,omitempty"`
	InMsgs        uint64   `json:"in_msgs"`
	OutMsgs       uint64   `json:"out_msgs"`
	InBytes       uint64   `json:"in_bytes"`
	OutBytes      uint64   `json:"out_bytes"`
	Reconnects    uint64   `json:"reconnects"`
}

type MQTTNATSAccount struct {
	Domain    string `json:"domain,omitempty"`
	Memory    uint64 `json:"memory_bytes"`
	Store     uint64 `json:"store_bytes"`
	Streams   int    `json:"streams"`
	Consumers int    `json:"consumers"`
}

type MQTTNATSStream struct {
	Name        string    `json:"name"`
	Messages    uint64    `json:"messages"`
	Bytes       uint64    `json:"bytes"`
	Consumers   int       `json:"consumers"`
	FirstSeq    uint64    `json:"first_seq"`
	LastSeq     uint64    `json:"last_seq"`
	NumSubjects uint64    `json:"num_subjects"`
	Created     time.Time `json:"created"`
	Error       string    `json:"error,omitempty"`
}

type MQTTNATSKVBucket struct {
	Bucket string `json:"bucket"`
	Values uint64 `json:"values"`
	Bytes  uint64 `json:"bytes"`
	TTL    string `json:"ttl,omitempty"`
	Error  string `json:"error,omitempty"`
}

// MQTTCluster mirrors the bridge GET /admin/cluster response: a read-only view
// of cluster members (from the heartbeat map) plus per-source HMAC failures.
type MQTTCluster struct {
	LocalInstanceID  string                `json:"local_instance_id"`
	LocalConnections int64                 `json:"local_connections"`
	Instances        []MQTTClusterInstance `json:"instances"`
	HMACFailures     map[string]int64      `json:"hmac_failures,omitempty"`
	// TakeoverOrderSkew counts cross-node takeovers where local/remote connect
	// timestamps differed by less than the clock-skew window; a rising value
	// signals inter-node clock divergence.
	TakeoverOrderSkew int64 `json:"takeover_order_skew"`
}

type MQTTClusterInstance struct {
	InstanceID string `json:"instance_id"`
	Addr       string `json:"addr"`
	Clients    int64  `json:"clients"`
	StartedAt  string `json:"started_at"`
	UpdatedAt  string `json:"updated_at"`
	LastSeenMs int64  `json:"last_seen_ms"`
	Self       bool   `json:"self"`
}

// MQTTClusterInspect mirrors GET /admin/cluster/inspect. Client is kept as a
// raw object so the dashboard tolerates field drift across bridge versions.
type MQTTClusterInspect struct {
	InstanceID string `json:"instance_id"`
	Client     any    `json:"client"`
}

// MQTTPool mirrors the bridge /pool response.
type MQTTPool struct {
	Size  int            `json:"size"`
	Slots []MQTTPoolSlot `json:"slots"`
}

type MQTTPoolSlot struct {
	Index      int   `json:"index"`
	Connected  bool  `json:"connected"`
	SubCount   int64 `json:"sub_count"`
	PubCount   int64 `json:"pub_count"`
	FlushCount int64 `json:"flush_count"`
	// BufferedBytes is the direct publish-side backpressure signal; the rest are
	// per-slot throughput/reconnect counters. Absent (zero) on older bridges.
	BufferedBytes int64 `json:"buffered_bytes"`
	OutMsgs       int64 `json:"out_msgs"`
	InMsgs        int64 `json:"in_msgs"`
	OutBytes      int64 `json:"out_bytes"`
	InBytes       int64 `json:"in_bytes"`
	Reconnects    int64 `json:"reconnects"`
}
