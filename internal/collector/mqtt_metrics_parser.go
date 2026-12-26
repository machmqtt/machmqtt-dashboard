package collector

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// knownMetricTags is the set of top-level json tags MQTTMetrics decodes into a
// typed field, built once by reflection so it cannot drift from the struct.
// UnmarshalJSON uses it to spot payload keys this build has no field for.
var knownMetricTags = sync.OnceValue(func() map[string]bool {
	tags := make(map[string]bool)
	t := reflect.TypeFor[MQTTMetrics]()
	for i := 0; i < t.NumField(); i++ {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if tag != "" && tag != "-" {
			tags[tag] = true
		}
	}
	return tags
})

// UnmarshalJSON decodes the typed fields as usual, then captures unknown
// numeric top-level keys into Uncurated so a metric added by a newer broker is
// visible under its wire name instead of silently dropped. Non-numeric unknowns
// (a future nested object, say) are skipped: they have no single-value
// rendering, and the next contract sync gives them a typed home.
func (m *MQTTMetrics) UnmarshalJSON(b []byte) error {
	type plainMetrics MQTTMetrics
	if err := json.Unmarshal(b, (*plainMetrics)(m)); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil
	}
	known := knownMetricTags()
	for k, v := range raw {
		if known[k] {
			continue
		}
		var f float64
		if json.Unmarshal(v, &f) == nil {
			if m.Uncurated == nil {
				m.Uncurated = make(map[string]float64)
			}
			m.Uncurated[k] = f
		}
	}
	return nil
}

func parsePrometheusMetrics(body string) *MQTTMetrics {
	// ConsumerPendingMessages is absent when JetStream is unavailable; sentinel -1
	// lets the UI distinguish "absent" from "zero pending".
	m := &MQTTMetrics{ConsumerPendingMessages: -1}

	// The license, reactor and pool families are absent as a whole when their
	// subsystem is not configured, so their sub-objects stay nil unless at least
	// one of the group's families appears — the same gating the broker applies
	// when it renders (and when it fills the pushed payload).
	var (
		lic      MQTTMetricsLicense
		reactor  MQTTMetricsReactor
		pool     MQTTMetricsPool
		poolSeen bool
		slotIdx  = map[int64]int{}
	)

	// poolSlot returns the accumulator for one slot= label, allocating on first
	// sight; the three per-slot families each carry one field of the same slot.
	poolSlot := func(line string) *MQTTMetricsPoolSlot {
		slot := parseInt(extractLabel(line, "slot"))
		if i, ok := slotIdx[slot]; ok {
			return &pool.Slots[i]
		}
		slotIdx[slot] = len(pool.Slots)
		pool.Slots = append(pool.Slots, MQTTMetricsPoolSlot{Slot: slot})
		return &pool.Slots[len(pool.Slots)-1]
	}

	// help collects # HELP lines by family so a captured unknown family carries
	// the broker's own description (HELP always precedes the family's samples).
	help := map[string]string{}

	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if h, ok := strings.CutPrefix(line, "# HELP "); ok {
			if fam, text, ok := strings.Cut(h, " "); ok {
				help[fam] = text
			}
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		name, value := parseMetricLine(line)
		switch name {
		// --- Connections ---
		case "machmqtt_connections_active":
			m.ConnectionsActive = parseInt(value)
		case "machmqtt_connections_total":
			m.ConnectionsTotal = parseInt(value)
		case "machmqtt_connections_max":
			m.ConnectionsMax = parseInt(value)
		// The umbrella counter is read as the broker renders it — the sum of the
		// eight other rejection reasons. It deliberately excludes mem_budget, so
		// RejectedMemBudget below is read on its own and must not be folded in.
		case "machmqtt_connections_rejected_total":
			m.ConnectionsRejected = parseInt(value)
		case "machmqtt_ws_connections_active":
			m.WSConnectionsActive = parseInt(value)
		case "machmqtt_ws_connections_total":
			m.WSConnectionsTotal = parseInt(value)

		// Raw transport sockets (pre-CONNECT; includes non-MQTT probes).
		case "machmqtt_sockets_open":
			m.SocketsOpen = parseInt(value)
		case "machmqtt_sockets_accepted_total":
			m.SocketsAccepted = parseInt(value)
		case "machmqtt_ws_sockets_open":
			m.WSSocketsOpen = parseInt(value)
		case "machmqtt_ws_sockets_accepted_total":
			m.WSSocketsAccepted = parseInt(value)

		// Connection rejections by reason.
		case "machmqtt_connections_rejected_by_reason_total":
			switch extractLabel(line, "reason") {
			case "max_conns":
				m.RejectedMaxConns = parseInt(value)
			case "mem_budget":
				m.RejectedMemBudget = parseInt(value)
			case "license":
				m.RejectedLicense = parseInt(value)
			case "session_identity":
				m.RejectedSessionIdentity = optionalInt(value)
			case "per_ip_conns":
				m.RejectedPerIPConns = parseInt(value)
			case "per_ip_accept":
				m.RejectedPerIPAccept = parseInt(value)
			case "pool_full":
				m.RejectedPoolFull = parseInt(value)
			case "connect_timeout":
				m.RejectedConnectTimeout = parseInt(value)
			case "auth_timeout":
				m.RejectedAuthTimeout = parseInt(value)
			case "worker_pool":
				m.RejectedWorkerPool = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// Post-CONNECT CONNACK rejections, keyed by reason code (hex, e.g. "0x88").
		case "machmqtt_connack_rejected_by_reason_total":
			if r := extractLabel(line, "reason"); r != "" {
				if m.ConnackRejectedByReason == nil {
					m.ConnackRejectedByReason = map[string]int64{}
				}
				m.ConnackRejectedByReason[r] = parseInt(value)
			}

		// SUBSCRIBE filters refused via a failure SUBACK, keyed by reason code
		// (hex, e.g. "0x87"), counted per rejected filter rather than per packet.
		case "machmqtt_suback_rejected_by_reason_total":
			if r := extractLabel(line, "reason"); r != "" {
				if m.SubackRejectedByReason == nil {
					m.SubackRejectedByReason = map[string]int64{}
				}
				m.SubackRejectedByReason[r] = parseInt(value)
			}

		// Server-initiated DISCONNECTs, keyed by reason code (hex, e.g. "0x8F").
		case "machmqtt_disconnects_sent_by_reason_total":
			if r := extractLabel(line, "reason"); r != "" {
				if m.DisconnectsSentByReason == nil {
					m.DisconnectsSentByReason = map[string]int64{}
				}
				m.DisconnectsSentByReason[r] = parseInt(value)
			}

		// Dispatch-pool saturation gauges.
		case "machmqtt_dispatch_slots_active":
			switch extractLabel(line, "pool") {
			case "tls":
				m.DispatchSlotsTLS = parseInt(value)
			case "websocket":
				m.DispatchSlotsWS = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Authentication ---
		case "machmqtt_auth_success_total":
			m.AuthSuccess = parseInt(value)
		case "machmqtt_auth_failure_total":
			// machmqtt emits only per-reason labeled series; sum them into the total
			// and also keep each reason distinct.
			v := parseInt(value)
			m.AuthFailure += v
			switch extractLabel(line, "reason") {
			case "bad_credentials":
				m.AuthFailBadCreds = v
			case "enhanced":
				m.AuthFailEnhanced = v
			case "locked":
				m.AuthFailLocked = v
			case "other":
				m.AuthFailOther = v
			case "license":
				m.AuthFailLicense = v
			case "token_expired":
				m.AuthFailTokenExpired = v
			case "bad_signature":
				m.AuthFailBadSignature = v
			case "claim_mismatch":
				m.AuthFailClaimMismatch = v
			case "token_revoked":
				m.AuthFailTokenRevoked = v
			case "jwks_unavailable":
				m.AuthFailJWKSUnavailable = v
			case "webhook_denied":
				m.AuthFailWebhookDenied = v
			case "webhook_unavailable":
				m.AuthFailWebhookUnavailable = v
			case "no_topic_claims":
				m.AuthFailNoTopicClaims = optionalInt(value)
			case "refused_without_error":
				m.AuthFailRefusedNoError = optionalInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_scram_sessions_active":
			m.ScramSessionsActive = parseInt(value)
		case "machmqtt_scram_sessions_refused_total":
			m.ScramSessionsRefused = optionalInt(value)
		case "machmqtt_auth_failure_tracker_entries":
			m.AuthFailureTrackerEntries = parseInt(value)

		// --- Auth webhook (the whole family is absent unless auth.type is http,
		// which is what AuthWebhookActive records) ---
		case "machmqtt_auth_webhook_requests_total":
			m.AuthWebhookRequests = parseInt(value)
			m.AuthWebhookActive = true
		case "machmqtt_auth_webhook_transport_failures_total":
			m.AuthWebhookTransportFailures = parseInt(value)
			m.AuthWebhookActive = true
		case "machmqtt_auth_webhook_inflight_rejected_total":
			m.AuthWebhookInflightRejected = parseInt(value)
			m.AuthWebhookActive = true

		case "machmqtt_nats_enforcement_fallback_total":
			m.NATSEnforcementFallback = parseInt(value)
		case "machmqtt_nats_enforcement_denied_total":
			m.NATSEnforcementDenied = parseInt(value)
		case "machmqtt_per_client_nats_conn_closed_total":
			m.PerClientNATSConnClosed = parseInt(value)

		// --- OAuth2 revoked-token list ---
		case "machmqtt_jti_denylist_entries":
			m.JTIDenyEntries = parseInt(value)
		case "machmqtt_jti_denylist_synced":
			m.JTIDenySynced = optionalInt(value)
		case "machmqtt_jti_denylist_active":
			m.JTIDenyActive = optionalInt(value)
		case "machmqtt_jti_denylist_malformed_total":
			m.JTIDenyMalformed = parseInt(value)
		case "machmqtt_jti_denylist_sweep_failures_total":
			m.JTIDenySweepFailures = parseInt(value)
		case "machmqtt_metric_unknown_reason_total":
			m.MetricUnknownReason = parseInt(value)
		case "machmqtt_license_capability_lapsed":
			setLabelled(&m.LicenseCapabilityLapsed, line, "capability", value)
		case "machmqtt_will_restore_total":
			setLabelled(&m.WillRestore, line, "outcome", value)

		// --- License feature-gate rejections ---
		case "machmqtt_license_feature_rejected_total":
			switch extractLabel(line, "feature") {
			case "auth_method":
				m.LicenseRejectedAuthMethod = parseInt(value)
			case "retain":
				m.LicenseRejectedRetain = parseInt(value)
			case "proxy_protocol":
				m.LicenseRejectedProxyProtocol = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Client messages (MQTT client ↔ broker) ---
		case "machmqtt_client_messages_received_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.MsgsRecvQoS0 = parseInt(value)
			case "1":
				m.MsgsRecvQoS1 = parseInt(value)
			case "2":
				m.MsgsRecvQoS2 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_client_messages_sent_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.MsgsSentQoS0 = parseInt(value)
			case "1":
				m.MsgsSentQoS1 = parseInt(value)
			case "2":
				m.MsgsSentQoS2 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_client_messages_redelivered_total":
			m.MsgsRedelivered = parseInt(value)

		// --- Server messages (broker ↔ NATS) ---
		case "machmqtt_server_messages_published_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.ServerPublishedQoS0 = parseInt(value)
			case "1":
				m.ServerPublishedQoS1 = parseInt(value)
			case "2":
				m.ServerPublishedQoS2 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_server_messages_consumed_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.ServerConsumedQoS0 = parseInt(value)
			case "1":
				m.ServerConsumedQoS1 = parseInt(value)
			case "2":
				m.ServerConsumedQoS2 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Will (Last-Will-and-Testament) ---
		case "machmqtt_will_published_total":
			m.WillPublished = parseInt(value)
		case "machmqtt_will_dropped_total":
			switch extractLabel(line, "reason") {
			case "queue_full":
				m.WillDroppedQueueFull = parseInt(value)
			case "publish_error":
				m.WillDroppedPublishError = parseInt(value)
			case "invalid_topic":
				m.WillDroppedInvalidTopic = parseInt(value)
			case "shutdown":
				m.WillDroppedShutdown = parseInt(value)
			case "retry_full":
				m.WillDroppedRetryFull = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_will_suppressed_total":
			switch extractLabel(line, "reason") {
			case "reconnected":
				m.WillSuppressedReconnect = parseInt(value)
			case "shutdown":
				m.WillSuppressedShutdown = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_will_pending":
			m.WillPending = parseInt(value)
		case "machmqtt_will_retry_pending":
			m.WillRetryPending = parseInt(value)
		case "machmqtt_client_messages_redelivery_suppressed_total":
			m.MsgsRedeliverySuppressed = parseInt(value)
		case "machmqtt_client_messages_dropped_before_connack_total":
			m.MsgsDroppedBeforeConnack = parseInt(value)
		case "machmqtt_client_messages_redelivery_foreign_packet_id_total":
			m.MsgsRedeliveryForeignPacketID = parseInt(value)
		case "machmqtt_completed_delivery_records":
			m.CompletedDeliveryRecords = optionalInt(value)
		case "machmqtt_completed_delivery_records_evicted_total":
			m.CompletedDeliveryRecordsEvicted = optionalInt(value)
		case "machmqtt_shared_subscription_messages_released_total":
			m.SharedMsgsReleased = optionalInt(value)
		case "machmqtt_shared_subscription_messages_returned_total":
			m.SharedMsgsReturned = optionalInt(value)
		case "machmqtt_retained_delivery_truncated_total":
			m.RetainedDeliveryTruncated = parseInt(value)
		case "machmqtt_max_connections":
			m.MaxConnections = parseInt(value)
		case "machmqtt_will_persist_failed_total":
			switch extractLabel(line, "reason") {
			case "write_failed":
				m.WillPersistFailedWrite = parseInt(value)
			case "queue_full":
				m.WillPersistFailedQueueFull = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_retained_refused_total":
			m.RetainedRefused = optionalInt(value)
		case "machmqtt_retain_persist_failed_total":
			switch extractLabel(line, "op") {
			case "put":
				m.RetainPersistFailedPut = parseInt(value)
			case "delete":
				m.RetainPersistFailedDelete = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Protocol ops ---
		case "machmqtt_subscriptions_total":
			m.Subscribes = parseInt(value)
		case "machmqtt_unsubscriptions_total":
			m.Unsubscribes = parseInt(value)
		case "machmqtt_keepalive_timeouts_total":
			m.KeepaliveTimeouts = parseInt(value)
		case "machmqtt_pingreq_rate_limited_total":
			m.PingreqRateLimited = parseInt(value)

		// --- NATS connection ---
		case "machmqtt_nats_disconnects_total":
			m.NATSDisconnects = parseInt(value)
		case "machmqtt_nats_reconnects_total":
			m.NATSReconnects = parseInt(value)
		case "machmqtt_nats_slow_consumer_total":
			m.NATSSlowConsumer = parseInt(value)

		// --- Reliability ---
		case "machmqtt_panics_recovered_total":
			m.PanicsRecovered = parseInt(value)
		case "machmqtt_hook_panics_total":
			m.HookPanics = parseInt(value)
		// Ungated families: the broker emits these regardless of bridge state, so
		// unlike the block above they must not imply BridgeUp.
		case "machmqtt_subscribe_consumer_failures_total":
			m.SubscribeConsumerFailures = parseInt(value)
		case "machmqtt_subscribe_consumer_retries_total":
			m.SubscribeConsumerRetries = parseInt(value)
		case "machmqtt_consumers_awaiting_reattach":
			m.ConsumersAwaitingReattach = parseInt(value)
		case "machmqtt_reattach_sweep_duration_ms":
			m.ReattachSweepDurationMs = parseInt(value)
		// 0/1 state gauges: a parsed 0 is a reported value, not an absent one.
		case "machmqtt_nats_connected":
			m.NATSConnected = parseInt(value)
		case "machmqtt_jetstream_degraded":
			m.JetStreamDegraded = parseInt(value)
		case "machmqtt_jetstream_restart_needed":
			m.JetStreamRestartNeeded = optionalInt(value)
		case "machmqtt_retained_loaded":
			m.RetainedLoaded = optionalInt(value)
		case "machmqtt_self_fenced":
			m.SelfFenced = optionalInt(value)
		case "machmqtt_self_fence_total":
			m.SelfFences = optionalInt(value)
		case "machmqtt_jetstream_available":
			// LIVE 0/1 gauge (state), unlike the _transitions counter below.
			m.JetStreamAvailable = parseInt(value)
		case "machmqtt_nats_server_version_supported":
			m.NATSServerVersionSupported = optionalInt(value)
		case "machmqtt_nats_stream_max_consumers":
			if stream := extractLabel(line, "stream"); stream != "" {
				if m.NATSStreamMaxConsumers == nil {
					m.NATSStreamMaxConsumers = map[string]int64{}
				}
				m.NATSStreamMaxConsumers[stream] = parseInt(value)
			}
		case "machmqtt_jetstream_transitions_total":
			m.JetStreamTransitions = parseInt(value)
		case "machmqtt_will_stale_clear_total":
			// Labeled by outcome; no unlabeled total is emitted.
			switch extractLabel(line, "outcome") {
			case "issued":
				m.WillStaleClearAttempted = parseInt(value)
			case "skipped":
				m.WillStaleClearSkipped = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_shared_consumer_recreated_total":
			m.SharedConsumerRecreated = parseInt(value)
		case "machmqtt_consumer_deleted_under_consume_total":
			m.ConsumerDeletedUnderConsume = parseInt(value)
		case "machmqtt_replace_overlap_dedupe_overflow_total":
			m.ReplaceOverlapDedupeOverflow = optionalInt(value)
		case "machmqtt_replace_owed_unconfirmed_total":
			m.ReplaceOwedUnconfirmed = optionalInt(value)
		case "machmqtt_hook_vetoes_total":
			m.HookVetoes = parseInt(value)
		case "machmqtt_sys_tree_published_total":
			m.SysTreePublished = parseInt(value)
		case "machmqtt_sys_publish_blocked_total":
			m.SysPublishBlocked = parseInt(value)
		case "machmqtt_publish_refused_topic_total":
			m.PublishRefusedTopic = parseInt(value)
		case "machmqtt_topic_levels_exceeded_total":
			m.TopicLevelsExceeded = parseInt(value)
		case "machmqtt_publish_rejected_state_total":
			// machmqtt emits only per-state labeled series; sum them into the
			// total and also keep each state distinct.
			v := parseInt(value)
			m.PublishRejectedState += v
			switch extractLabel(line, "state") {
			case "connecting":
				m.PublishRejectedStateConnecting = v
			case "authenticating":
				m.PublishRejectedStateAuthenticating = v
			case "disconnecting":
				m.PublishRejectedStateDisconnecting = v
			case "closed":
				m.PublishRejectedStateClosed = v
			case "other":
				m.PublishRejectedStateOther = v
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_publish_rejected_qos_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.PublishRejectedQoS0 = parseInt(value)
			case "1":
				m.PublishRejectedQoS1 = parseInt(value)
			case "2":
				m.PublishRejectedQoS2 = parseInt(value)
			case "3":
				m.PublishRejectedQoS3 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_tls_handshake_failures_total":
			m.TLSHandshakeFailures = parseInt(value)
		case "machmqtt_proxy_protocol_errors_total":
			m.ProxyProtocolErrors = parseInt(value)
		case "machmqtt_ws_upgrade_failures_total":
			m.WSUpgradeFailures = parseInt(value)
		case "machmqtt_ws_protocol_violations_total":
			m.WSProtocolViolations = parseInt(value)
		case "machmqtt_flowcontrol_overflow_total":
			m.FlowcontrolOverflow = parseInt(value)
		case "machmqtt_credential_expiry_disconnects_total":
			m.CredentialExpiryDisconnects = parseInt(value)
		case "machmqtt_mtls_identity_fallback_total":
			switch extractLabel(line, "reason") {
			case "license":
				m.MTLSIdentityFallbackLicense = parseInt(value)
			case "no_match":
				m.MTLSIdentityFallbackNoMatch = parseInt(value)
			case "no_cert":
				m.MTLSIdentityFallbackNoCert = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_otel_histogram_skew_clamped_total":
			m.OTelHistogramSkewClamped = parseInt(value)

		// --- Durability / DLQ ---
		// QoS2ServerPublishFailed is the PUBREL-stage failure only; store-time
		// QoS 2 failures land in server_publish_failed_total{qos="2"} and
		// server_publish_dropped_total, so the counters never double-count.
		case "machmqtt_qos2_server_publish_failed_total":
			m.QoS2ServerPublishFailed = parseInt(value)
		case "machmqtt_qos1_client_send_failed_total":
			m.QoS1ClientSendFailed = parseInt(value)
		case "machmqtt_qos2_client_send_failed_total":
			m.QoS2ClientSendFailed = parseInt(value)
		case "machmqtt_qos2_sync_persist_failed_total":
			m.QoS2SyncPersistFailed = parseInt(value)
		case "machmqtt_qos2_await_rel_expired_total":
			m.QoS2AwaitRelExpired = parseInt(value)
		case "machmqtt_server_publish_failed_total":
			switch extractLabel(line, "qos") {
			case "0":
				m.ServerPublishFailedQoS0 = parseInt(value)
			case "1":
				m.ServerPublishFailedQoS1 = parseInt(value)
			case "2":
				m.ServerPublishFailedQoS2 = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_qos0_messages_shed_total":
			m.QoS0MessagesShed = parseInt(value)
		case "machmqtt_oversized_dropped_total":
			m.OversizedDropped = parseInt(value)
		case "machmqtt_publish_outage_disconnects_total":
			m.PublishOutageDisconnects = parseInt(value)
		case "machmqtt_server_publish_dropped_total":
			m.ServerPublishDropped = parseInt(value)
		case "machmqtt_messages_dead_lettered_total":
			m.MessagesDeadLettered = parseInt(value)
		case "machmqtt_poison_messages_terminated_total":
			m.PoisonMessagesTerminated = parseInt(value)
		case "machmqtt_delivery_handback_abandoned_total":
			m.HandBacksAbandoned = optionalInt(value)
		case "machmqtt_dead_letter_write_failed_total":
			m.DeadLetterWriteFailed = parseInt(value)
		case "machmqtt_outbound_queue_dropped_total":
			m.OutboundQueueDropped = parseInt(value)
		case "machmqtt_outbound_control_reserve_used_total":
			m.OutboundControlReserveUsed = optionalInt(value)
		case "machmqtt_outbound_evictions_total":
			m.OutboundEvictions = parseInt(value)
		case "machmqtt_outbound_stall_evictions_total":
			m.OutboundStallEvictions = parseInt(value)
		case "machmqtt_outbound_over_ceiling_sweeps_total":
			m.OutboundOverCeilingSweeps = parseInt(value)
		case "machmqtt_outbound_evict_no_candidate_sweeps_total":
			m.OutboundEvictNoCandidateSweeps = parseInt(value)
		case "machmqtt_outbound_stalled_connections":
			m.OutboundStalledConns = parseInt(value)
		case "machmqtt_outbound_bytes":
			m.OutboundBytes = parseInt(value)
		case "machmqtt_bytes_received_total":
			m.InboundBytes = parseInt(value)
		case "machmqtt_bytes_sent_total":
			m.BytesSent = parseInt(value)
		case "machmqtt_retained_verify_failures_total":
			m.RetainVerifyFailures = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_will_verify_failures_total":
			m.WillVerifyFailures = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_session_verify_failures_total":
			m.SessionVerifyFailures = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_session_unsigned_accepted_total":
			m.SessionUnsignedAccepted = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_session_signing_key_present":
			m.SessionSigningKeyPresent = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_session_signing_required":
			m.SessionSigningRequired = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_subscribe_flush_failures_total":
			m.SubscribeFlushFailures = parseInt(value)
			m.BridgeUp = true

		// --- Capacity & memory gauges ---
		case "machmqtt_retained_messages":
			m.RetainedMessages = parseInt(value)
		case "machmqtt_packet_ids_reserved":
			m.PacketIDsReserved = optionalInt(value)
		case "machmqtt_inflight_out_messages":
			m.InflightOutMessages = parseInt(value)
		case "machmqtt_subscriptions_active":
			m.SubscriptionsActive = parseInt(value)

		// --- Bridge / pool health ---
		case "machmqtt_pool_slot_connected":
			m.PoolSlotConnected = parseInt(value)
		case "machmqtt_pool_slot_rebuilds_total":
			m.PoolSlotRebuilds = parseInt(value)

		// --- NATS connection pool (machmqtt_pool_*) ---
		// The per-slot trio is emitted only while the pool has sampled slots, so
		// the aggregate gauges alone are enough to establish the sub-object.
		case "machmqtt_pool_size":
			pool.Size = parseInt(value)
			poolSeen = true
		case "machmqtt_pool_buffered_bytes":
			pool.BufferedBytes = parseInt(value)
			poolSeen = true
		case "machmqtt_pool_buffered_bytes_max":
			pool.BufferedBytesMax = parseInt(value)
			poolSeen = true
		case "machmqtt_pool_slot_buffered_bytes":
			poolSlot(line).BufferedBytes = parseInt(value)
			poolSeen = true
		case "machmqtt_pool_slot_out_msgs_total":
			poolSlot(line).OutMsgs = parseInt(value)
			poolSeen = true
		case "machmqtt_pool_slot_in_msgs_total":
			poolSlot(line).InMsgs = parseInt(value)
			poolSeen = true

		// --- I/O reactor diagnostics (machmqtt_reactor_*) ---
		case "machmqtt_reactor_task_queue_depth":
			reactor.TaskQueueDepth = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_task_queue_depth_max":
			reactor.TaskQueueDepthMax = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_loop_panics_total":
			reactor.LoopPanics = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_read_continuations_total":
			reactor.ReadContinuations = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_write_backpressure_total":
			reactor.WriteBackpressure = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_feed_write_overflows_total":
			reactor.FeedWriteOverflows = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_feed_read_overflows_total":
			reactor.FeedReadOverflows = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_loop_deaths_total":
			reactor.LoopDeaths = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_registered_slots":
			reactor.RegisteredSlots = parseInt(value)
			m.Reactor = &reactor
		case "machmqtt_reactor_stale_events_total":
			reactor.StaleEvents = parseInt(value)
			m.Reactor = &reactor

		case "machmqtt_bridge_primary_rebuilds_total":
			m.BridgePrimaryRebuilds = parseInt(value)
		case "machmqtt_bridge_rebuilds_degraded_total":
			m.BridgeRebuildsDegraded = parseInt(value)
		case "machmqtt_bridge_consumer_reattach_total":
			switch extractLabel(line, "result") {
			case "reattached":
				m.BridgeConsumerReattached = parseInt(value)
			case "force_disconnected":
				m.BridgeConsumerForceDisconnected = parseInt(value)
			case "push_force_disconnected":
				m.BridgeConsumerPushForceDisconnected = parseInt(value)
			case "core_shared_force_disconnected":
				m.BridgeConsumerCoreSharedForceDisconnected = optionalInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Throttling & ACL ---
		case "machmqtt_aggregate_publish_limit_msgs_per_sec":
			m.AggregatePublishLimit = parseInt(value)
		case "machmqtt_publish_throttled_total":
			switch extractLabel(line, "scope") {
			case "per_client":
				m.PublishThrottledPerClient = parseInt(value)
			case "aggregate":
				m.PublishThrottledAggregate = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_acl_denied_total":
			switch extractLabel(line, "action") {
			case "publish":
				m.ACLDeniedPublish = parseInt(value)
			case "subscribe":
				m.ACLDeniedSubscribe = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}

		// --- Cluster counters (the whole group is absent unless clustering is
		// enabled, which is what ClusterEnabled records) ---
		case "machmqtt_cluster_inspect_timeouts_total":
			m.ClusterInspectTimeouts = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_takeover_dropped_total":
			m.ClusterTakeoverDropped = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_takeover_order_skew_total":
			m.ClusterTakeoverOrderSkew = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_takeover_release_timeouts_total":
			m.ClusterTakeoverReleaseTimeouts = optionalInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_heartbeat_publish_failures_total":
			m.ClusterHeartbeatPublishFailures = parseInt(value)
			m.ClusterEnabled = true

		// Per-source cluster HMAC verification failures. Source IDs can embed
		// client-derived strings, so the label value arrives escaped.
		case "machmqtt_cluster_hmac_failures_total":
			if src := extractLabel(line, "source_instance_id"); src != "" {
				m.ClusterHMACFailures = append(m.ClusterHMACFailures,
					MQTTHMACFailure{SourceInstanceID: src, Count: parseInt(value)})
				m.ClusterEnabled = true
			}

		// --- Session-ownership lease (epoch-fenced cluster takeover) ---
		case "machmqtt_cluster_lease_acquired_total":
			m.ClusterLeaseAcquired = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_transferred_total":
			m.ClusterLeaseTransferred = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_reclaimed_total":
			m.ClusterLeaseReclaimed = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_conflicts_total":
			m.ClusterLeaseConflicts = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_watcher_kicks_total":
			m.ClusterLeaseWatcherKicks = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_revision_regressions_total":
			m.ClusterLeaseRevisionRegressions = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_lease_release_failed_total":
			m.ClusterLeaseReleaseFailed = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_cluster_owned_leases":
			m.ClusterOwnedLeases = parseInt(value)
			m.ClusterEnabled = true
		case "machmqtt_session_fencing_rejected_total":
			m.SessionFencingRejected = parseInt(value)
			m.SessionsUp = true

		case "machmqtt_session_discards_owed":
			m.SessionDiscardsOwed = optionalInt(value)
			m.SessionsUp = true
		case "machmqtt_session_discards_refused_total":
			m.SessionDiscardsRefused = optionalInt(value)
			m.SessionsUp = true
		case "machmqtt_session_discards_abandoned_total":
			m.SessionDiscardsAbandoned = optionalInt(value)
			m.SessionsUp = true
		case "machmqtt_session_owner_unknown_retries_total":
			m.SessionOwnerUnknownRetries = optionalInt(value)
			m.SessionsUp = true
		case "machmqtt_session_handover_teardown_unfinished_total":
			m.SessionHandoverTeardownUnfinished = optionalInt(value)
			m.SessionsUp = true

		// --- Session resume, sweep and shared-group upkeep ---
		case "machmqtt_client_messages_resume_missing_total":
			switch extractLabel(line, "reason") {
			case "lost":
				m.MsgsResumeMissing = optionalInt(value)
			case "unproven":
				m.MsgsResumeMissingUnproven = optionalInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_session_resume_refused_total":
			switch extractLabel(line, "reason") {
			case "consumer_unread":
				m.SessionResumeConsumerUnread = optionalInt(value)
			case "bindings_unread":
				m.SessionResumeBindingsUnread = optionalInt(value)
			case "consumer_appeared":
				m.SessionResumeConsumerAppeared = optionalInt(value)
			case "restore_failed":
				m.SessionResumeRestoreFailed = optionalInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
		case "machmqtt_session_resume_read_failures_total":
			setLabelled(&m.ResumeReadFailures, line, "reason", value)
		case "machmqtt_session_sweep_expired_total":
			m.SessionSweepExpired = optionalInt(value)
		case "machmqtt_session_sweep_skipped_total":
			setLabelled(&m.SessionSweepSkipped, line, "reason", value)
		case "machmqtt_session_sweep_last_completed_timestamp_seconds":
			m.SessionSweepCompleted = optionalInt(value)
		case "machmqtt_shared_groups_ended_total":
			m.SharedGroupsEnded = optionalInt(value)
		case "machmqtt_shared_groups_kept_total":
			setLabelled(&m.SharedGroupsKept, line, "reason", value)
		case "machmqtt_msg_stream_headroom_bytes":
			m.MsgStreamHeadroomBytes = optionalInt(value)

		// --- Queue backpressure ---
		case "machmqtt_worker_pool_queue_depth":
			m.WorkerPoolQueueDepth = parseInt(value)
		case "machmqtt_op_queue_depth":
			m.OpQueueDepth = parseInt(value)
		case "machmqtt_op_queue_bytes":
			m.OpQueueBytes = parseInt(value)
		case "machmqtt_op_suspended_conns":
			m.OpSuspendedConns = parseInt(value)
		// The shed counters carry the broker's own suffixes: two of the three
		// families already end in "bytes"/"depth" and still take the counter
		// "_total", hence the doubled tail on op_shed_qos0_total_bytes_total.
		case "machmqtt_op_shed_qos0_per_conn_bytes_total":
			m.OpShedQoS0PerConnBytes = parseInt(value)
		case "machmqtt_op_shed_qos0_total_bytes_total":
			m.OpShedQoS0TotalBytes = parseInt(value)
		case "machmqtt_op_shed_qos0_depth_total":
			m.OpShedQoS0Depth = parseInt(value)
		case "machmqtt_op_dispatch_batches_total":
			m.OpDispatchBatches = parseInt(value)
		case "machmqtt_op_dispatch_messages_total":
			m.OpDispatchMessages = parseInt(value)
		case "machmqtt_op_suspend_events_total":
			m.OpSuspendEvents = parseInt(value)
		case "machmqtt_op_pool_queue_depth":
			m.OpPoolQueueDepth = parseInt(value)
		case "machmqtt_op_pool_rejected_total":
			m.OpPoolRejected = parseInt(value)
		case "machmqtt_slow_op_pool_queue_depth":
			m.SlowOpPoolQueueDepth = optionalInt(value)
		case "machmqtt_slow_op_pool_busy_workers":
			m.SlowOpPoolBusy = optionalInt(value)
		case "machmqtt_slow_op_pool_workers":
			m.SlowOpPoolWorkers = optionalInt(value)
		case "machmqtt_slow_op_pool_rejected_total":
			m.SlowOpPoolRejected = optionalInt(value)
		case "machmqtt_reauth_pool_rejected_total":
			m.ReAuthPoolRejected = optionalInt(value)
		case "machmqtt_consumer_change_waits_given_up_total":
			m.ConsumerChangeWaitsGivenUp = optionalInt(value)
		case "machmqtt_consumer_deletes_untracked_total":
			m.ConsumerDeletesUntracked = optionalInt(value)
		case "machmqtt_consumer_deletes_given_up_total":
			m.ConsumerDeletesGivenUp = optionalInt(value)
		case "machmqtt_op_queue_dropped_total":
			// machmqtt emits only per-reason labeled series; sum them into the
			// total and also keep each reason distinct.
			v := parseInt(value)
			m.OpQueueDropped += v
			switch extractLabel(line, "reason") {
			case "pool_full":
				m.OpQueueDroppedPoolFull = v
			case "handler_error":
				m.OpQueueDroppedHandlerError = v
			case "slot_closed":
				m.OpQueueDroppedSlotClosed = v
			case "close_race":
				m.OpQueueDroppedCloseRace = v
			case "worker_abort":
				m.OpQueueDroppedWorkerAbort = v
			case "other":
				m.OpQueueDroppedOther = v
			default:
				m.captureUncurated(name, line, value, help)
			}

		case "machmqtt_drain_ack_unwritable_total":
			m.DrainAckUnwritable = parseInt(value)

		// --- Session / consumer persistence (the four consumer/session families
		// below are absent unless the bridge is up, which is what BridgeUp
		// records; the persist-failure family gates on the session store) ---
		case "machmqtt_consumer_seq_map_entries":
			m.ConsumerSeqMapEntries = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_consumer_deletes_dropped_total":
			m.ConsumerDeletesDropped = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_consumer_delete_races_total":
			m.ConsumerDeleteRaces = parseInt(value)
			m.BridgeUp = true
		// A gauge, so no _total suffix and the value may fall as sessions migrate
		// off the pre-1.2.0 consumer names.
		case "machmqtt_legacy_named_consumers":
			m.LegacyNamedConsumers = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_shared_group_consumers":
			m.SharedGroupConsumers = optionalInt(value)
			m.BridgeUp = true
		case "machmqtt_shared_group_limit":
			m.SharedGroupLimit = optionalInt(value)
			m.BridgeUp = true
		case "machmqtt_shared_groups_refused_total":
			m.SharedGroupsRefused = optionalInt(value)
			m.BridgeUp = true
		case "machmqtt_jetstream_api_errors":
			m.JetStreamAPIErrors = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_jetstream_api_requests":
			m.JetStreamAPIRequests = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_jetstream_health_probe_failures_total":
			m.JetStreamHealthProbeFailures = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_stream_ensure_retries_total":
			m.StreamEnsureRetries = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_stream_ensure_stalls_total":
			m.StreamEnsureStalls = parseInt(value)
			m.BridgeUp = true
		// One family, split by path: sync_connect is the clean-start path whose
		// increments are CONNECTs refused 0x88; async_death is log-only.
		case "machmqtt_session_qos2_purge_failures_total":
			switch extractLabel(line, "path") {
			case "sync_connect":
				m.SessionQoS2PurgeFailuresSyncConnect = parseInt(value)
			case "async_death":
				m.SessionQoS2PurgeFailuresAsyncDeath = parseInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
			m.BridgeUp = true
		case "machmqtt_session_deletes_dropped_total":
			m.SessionDeletesDropped = parseInt(value)
			m.BridgeUp = true
		case "machmqtt_session_persist_failed_total":
			switch extractLabel(line, "reason") {
			case "write_failed":
				m.SessionPersistFailedWriteFailed = parseInt(value)
			case "queue_full":
				m.SessionPersistFailedQueueFull = parseInt(value)
			case "panic":
				m.SessionPersistPanics = parseInt(value)
			case "before_ack":
				m.SessionPersistFailedBeforeAck = optionalInt(value)
			case "handover_lost":
				m.SessionPersistHandoverLost = optionalInt(value)
			default:
				m.captureUncurated(name, line, value, help)
			}
			m.SessionsUp = true

		// --- Reliability extras ---
		case "machmqtt_tls_cert_reload_failures_total":
			m.TLSCertReloadFailures = parseInt(value)
		case "machmqtt_oauth2_jwks_fetch_failures_total":
			m.OAuth2JWKSFetchFailures = parseInt(value)
		case "machmqtt_oauth2_token_cache_evictions_total":
			m.OAuth2TokenCacheEvictions = parseInt(value)
		case "machmqtt_audit_write_failures_total":
			m.AuditWriteFailures = parseInt(value)

		// --- License manager (machmqtt_license_*; absent as a group when no
		// license manager is configured). The feature-gate rejection counters
		// above are core metrics and are NOT part of this group. HasExpiry is
		// inferred from the expires_timestamp family, which the broker emits
		// only for a license that has an expiry. ---
		case "machmqtt_license_valid":
			lic.Valid = parseInt(value)
			m.License = &lic
		case "machmqtt_license_status":
			lic.Status = parseInt(value)
			m.License = &lic
		case "machmqtt_license_expires_timestamp":
			lic.ExpiresTimestamp = parseInt(value)
			lic.HasExpiry = true
			m.License = &lic
		case "machmqtt_license_connections_limit":
			lic.ConnectionsLimit = parseInt(value)
			m.License = &lic
		case "machmqtt_license_connections_global":
			lic.ConnectionsGlobal = parseInt(value)
			m.License = &lic
		case "machmqtt_license_max_qos":
			lic.MaxQoS = parseInt(value)
			m.License = &lic
		case "machmqtt_license_instances":
			lic.Instances = parseInt(value)
			m.License = &lic
		case "machmqtt_license_degraded":
			lic.Degraded = parseInt(value)
			m.License = &lic
		case "machmqtt_license_block_confirmed":
			lic.BlockConfirmed = parseInt(value)
			m.License = &lic
		case "machmqtt_license_capacity_clamped":
			lic.CapacityClamped = parseInt(value)
			m.License = &lic
		case "machmqtt_license_clamp_floor":
			lic.ClampFloor = parseInt(value)
			m.License = &lic
		case "machmqtt_license_peer_discrepancy":
			lic.PeerDiscrepancy = parseInt(value)
			m.License = &lic
		case "machmqtt_license_permission_violations_total":
			lic.PermissionViolations = parseInt(value)
			m.License = &lic
		case "machmqtt_license_heartbeat_publish_failures_total":
			lic.HeartbeatPublishFailures = parseInt(value)
			m.License = &lic

		// --- JetStream / consumer gauges ---
		case "machmqtt_session_write_behind_depth":
			m.SessionWriteBehindDepth = parseInt(value)
		case "machmqtt_consumer_pending_messages":
			m.ConsumerPendingMessages = parseInt(value)
		case "machmqtt_stalled_consumers":
			m.StalledConsumers = parseInt(value)

		// --- Histograms (count + sum only; _bucket lines are ignored) ---
		// Exact-name match avoids accidentally matching _bucket{le=...} lines.
		case "machmqtt_publish_latency_seconds_count":
			m.PublishLatencyCount = parseInt(value)
		case "machmqtt_publish_latency_seconds_sum":
			m.PublishLatencySumSeconds = parseFloat(value)
		case "machmqtt_auth_duration_seconds_count":
			m.AuthDurationCount = parseInt(value)
		case "machmqtt_auth_duration_seconds_sum":
			m.AuthDurationSumSeconds = parseFloat(value)
		case "machmqtt_auth_webhook_duration_seconds_count":
			m.AuthWebhookDurationCount = parseInt(value)
		case "machmqtt_auth_webhook_duration_seconds_sum":
			m.AuthWebhookDurationSumSeconds = parseFloat(value)
		case "machmqtt_jetstream_publish_duration_seconds_count":
			m.JSPublishDurationCount = parseInt(value)
		case "machmqtt_jetstream_publish_duration_seconds_sum":
			m.JSPublishDurationSumSeconds = parseFloat(value)
		case "machmqtt_qos2_sync_persist_duration_seconds_count":
			m.QoS2SyncPersistDurationCount = parseInt(value)
		case "machmqtt_qos2_sync_persist_duration_seconds_sum":
			m.QoS2SyncPersistDurationSumSeconds = parseFloat(value)
		case "machmqtt_subscribe_duration_seconds_count":
			m.SubscribeDurationCount = parseInt(value)
		case "machmqtt_subscribe_duration_seconds_sum":
			m.SubscribeDurationSumSeconds = parseFloat(value)
		case "machmqtt_dispatch_wait_seconds_count":
			m.DispatchWaitCount = parseInt(value)
		case "machmqtt_dispatch_wait_seconds_sum":
			m.DispatchWaitSumSeconds = parseFloat(value)
		case "machmqtt_tls_handshake_duration_seconds_count":
			m.TLSHandshakeDurationCount = parseInt(value)
		case "machmqtt_tls_handshake_duration_seconds_sum":
			m.TLSHandshakeDurationSumSeconds = parseFloat(value)

		// --- Process resources ---
		// Both read -1 when the value could not be sampled, which parseInt
		// preserves; ProcessMaxFDs reads 0 for unlimited.
		case "machmqtt_process_open_fds":
			m.ProcessOpenFDs = parseInt(value)
		case "machmqtt_process_max_fds":
			m.ProcessMaxFDs = parseInt(value)

		// --- Go runtime ---
		case "machmqtt_go_goroutines":
			m.GoGoroutines = parseInt(value)
		case "machmqtt_go_heap_inuse_bytes":
			m.GoHeapInuseBytes = parseInt(value)
		case "machmqtt_go_alloc_bytes_total":
			m.GoAllocBytesTotal = parseInt(value)
		case "machmqtt_go_gc_cycles_total":
			m.GoGCCycles = parseInt(value)
		case "machmqtt_go_gc_pause_ns_total":
			m.GoGCPauseNsTotal = parseInt(value)

		// --- Instance identity ---
		case "machmqtt_instance_info":
			m.InstanceID = extractLabel(line, "instance_id")

		// --- Operator drain state ---
		case "machmqtt_drained":
			m.Drained = parseInt(value)

		default:
			switch {
			// Histogram bucket series. The exposition renders CUMULATIVE counts, so
			// they are accumulated as scraped and differenced back to the raw
			// per-bucket counts the push path carries once the body is consumed.
			// Unknown families' buckets are swallowed here too, never captured.
			case strings.HasSuffix(name, "_bucket"):
				if arr := m.histBuckets(strings.TrimSuffix(name, "_bucket")); arr != nil {
					if i := histBucketIndex(extractLabel(line, "le")); i >= 0 {
						arr[i] = parseInt(value)
					}
				}
			// Anything else in the broker's namespace is a metric this build has no
			// curated field for — capture it verbatim (name plus label block) so it
			// is visible immediately rather than silently dropped. Non-machmqtt
			// families (a proxy's own metrics, say) stay ignored.
			case strings.HasPrefix(name, "machmqtt_"):
				m.captureUncurated(name, line, value, help)
			}
		}
	}

	for _, family := range histogramFamilies {
		bucketsCumulativeToRaw(m.histBuckets(family))
	}

	if poolSeen {
		// Slots are keyed by their slot= label rather than by position, so sort
		// them to match the ascending order the push path carries.
		slices.SortFunc(pool.Slots, func(a, b MQTTMetricsPoolSlot) int {
			return cmp.Compare(a.Slot, b.Slot)
		})
		m.Pool = &pool
	}
	return m
}

// histogramFamilies lists every histogram family whose buckets the dashboard
// stores, so the cumulative-to-raw pass covers all of them.
var histogramFamilies = []string{
	"machmqtt_publish_latency_seconds",
	"machmqtt_auth_duration_seconds",
	"machmqtt_auth_webhook_duration_seconds",
	"machmqtt_jetstream_publish_duration_seconds",
	"machmqtt_qos2_sync_persist_duration_seconds",
	"machmqtt_subscribe_duration_seconds",
	"machmqtt_dispatch_wait_seconds",
	"machmqtt_tls_handshake_duration_seconds",
}

// parseMetricLine splits a Prometheus text line into the metric name (the part
// before the first '{', or the first whitespace-delimited token) and the sample
// value. A sample may carry an optional trailing timestamp, on labelled and
// unlabelled lines alike, so only the first token after the label block (or
// after the name) is the value.
func parseMetricLine(line string) (name, value string) {
	if idx := strings.IndexByte(line, '{'); idx >= 0 {
		name = line[:idx]
		end := labelBlockEnd(line, idx)
		if end < 0 {
			return name, ""
		}
		if fields := strings.Fields(line[end+1:]); len(fields) >= 1 {
			value = fields[0]
		}
		return name, value
	}
	if parts := strings.Fields(line); len(parts) >= 2 {
		return parts[0], parts[1]
	}
	return "", ""
}

// labelBlockEnd returns the index of the '}' that closes the label block opening
// at open, ignoring braces inside quoted label values (source instance IDs and
// other client-derived label values can contain them).
func labelBlockEnd(line string, open int) int {
	inQuote := false
	for i := open + 1; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if inQuote {
				i++ // an escaped byte is never a delimiter
			}
		case '"':
			inQuote = !inQuote
		case '}':
			if !inQuote {
				return i
			}
		}
	}
	return -1
}

// captureUncurated records a sample this build has no curated field for under
// its wire name plus label block, with the family's HELP text when one was
// seen. It serves two cases that used to be treated differently: a family the
// dashboard does not know at all, and a NEW LABEL VALUE on a family it does
// know (a reason= the broker added after this build). The second used to fall
// through a label switch with no default and vanish without trace, which is
// exactly the silent gap the broker's own reason counters were built to close.
func (m *MQTTMetrics) captureUncurated(name, line, value string, help map[string]string) {
	if m.Uncurated == nil {
		m.Uncurated = make(map[string]float64)
	}
	key := name
	if i := strings.IndexByte(line, '{'); i >= 0 {
		if end := labelBlockEnd(line, i); end > i {
			key = name + line[i:end+1]
		}
	}
	m.Uncurated[key] = parseFloat(value)
	if h, ok := help[name]; ok {
		if m.UncuratedHelp == nil {
			m.UncuratedHelp = make(map[string]string)
		}
		m.UncuratedHelp[name] = h
	}
}

// extractLabel returns the unescaped value of a single label key from the
// '{...}' portion of a Prometheus text line, e.g.
// extractLabel(`foo{reason="bar"} 1`, "reason") returns "bar". The key must
// match a whole label name — one starting right after '{' or after a separating
// ',' — so asking for "instance_id" never matches "source_instance_id".
// Returns "" when the key is absent or the label block is malformed.
func extractLabel(line, key string) string {
	i := strings.IndexByte(line, '{')
	if i < 0 {
		return ""
	}
	for i++; i < len(line) && line[i] != '}'; {
		eq := strings.IndexByte(line[i:], '=')
		if eq < 0 {
			return ""
		}
		name := strings.TrimSpace(line[i : i+eq])
		i += eq + 1
		if i >= len(line) || line[i] != '"' {
			return ""
		}
		val, next, ok := scanLabelValue(line, i+1)
		if !ok {
			return ""
		}
		if name == key {
			return val
		}
		for i = next; i < len(line) && (line[i] == ',' || line[i] == ' '); i++ {
		}
	}
	return ""
}

// scanLabelValue reads a quoted label value starting at i (the first byte past
// the opening quote), resolving the three escapes the Prometheus exposition
// format defines (\\, \" and \n), and returns the value together with the index
// just past the closing quote. A single left-to-right pass is required: chained
// replacements would turn the two-character sequence \\n into a newline.
func scanLabelValue(line string, i int) (value string, next int, ok bool) {
	var b strings.Builder
	for i < len(line) {
		switch c := line[i]; c {
		case '"':
			return b.String(), i + 1, true
		case '\\':
			i++
			if i >= len(line) {
				return "", i, false
			}
			switch line[i] {
			case 'n':
				b.WriteByte('\n')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				// Not an escape this format defines; keep both bytes verbatim.
				b.WriteByte('\\')
				b.WriteByte(line[i])
			}
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", i, false
}

// parseInt reads an integral sample value. The exposition format permits any
// float form even for counters ("1e+06", "1.5"), so parse as a float and
// convert; an unparseable or NaN sample reads zero, and values beyond int64
// saturate rather than taking Go's undefined out-of-range conversion.
func parseInt(s string) int64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0
	}
	switch {
	case f >= math.MaxInt64:
		return math.MaxInt64
	case f <= math.MinInt64:
		return math.MinInt64
	}
	return int64(f)
}

// optionalInt is parseInt for a field that must stay nil when the broker does
// not report it.
func optionalInt(s string) *int64 {
	v := parseInt(s)
	return &v
}

// setLabelled files a sample under its label's value, creating the map on the
// family's first line. A value this build does not know is kept, not dropped.
func setLabelled(dst *map[string]int64, line, label, value string) {
	if *dst == nil {
		*dst = map[string]int64{}
	}
	if key := extractLabel(line, label); key != "" {
		(*dst)[key] = parseInt(value)
	}
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// histBuckets returns the bucket array for a histogram family name (the metric
// name without its _bucket suffix), or nil for a family the dashboard does not
// track.
func (m *MQTTMetrics) histBuckets(family string) *MQTTHistogramBuckets {
	switch family {
	case "machmqtt_publish_latency_seconds":
		return &m.PublishLatencyBuckets
	case "machmqtt_auth_duration_seconds":
		return &m.AuthDurationBuckets
	case "machmqtt_auth_webhook_duration_seconds":
		return &m.AuthWebhookDurationBuckets
	case "machmqtt_jetstream_publish_duration_seconds":
		return &m.JSPublishDurationBuckets
	case "machmqtt_qos2_sync_persist_duration_seconds":
		return &m.QoS2SyncPersistDurationBuckets
	case "machmqtt_subscribe_duration_seconds":
		return &m.SubscribeDurationBuckets
	case "machmqtt_dispatch_wait_seconds":
		return &m.DispatchWaitBuckets
	case "machmqtt_tls_handshake_duration_seconds":
		return &m.TLSHandshakeDurationBuckets
	}
	return nil
}

// histBucketIndex maps an le= label to its index in MQTTHistogramBounds. Bounds
// are rendered with %g ("1", not "1.0"), so compare parsed floats rather than
// strings. Returns -1 for "+Inf" — that series is the histogram's _count, not a
// stored bucket — and for any bound the dashboard does not know.
func histBucketIndex(le string) int {
	b, err := strconv.ParseFloat(le, 64)
	if err != nil || math.IsInf(b, 0) || math.IsNaN(b) {
		return -1
	}
	return slices.Index(MQTTHistogramBounds[:], b)
}

// UnmarshalJSON places a push-payload bucket array by its length: the current
// layout is copied as-is, an older broker's layout is spread onto the bounds it
// shares with the current one, and any other length is left empty rather than
// copied positionally, which would file every count under the wrong bound.
func (h *MQTTHistogramBuckets) UnmarshalJSON(b []byte) error {
	var raw []int64
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*h = MQTTHistogramBuckets{}
	switch len(raw) {
	case 0:
		// null or [] — nothing observed, nothing to place.
	case MQTTHistogramBucketCount:
		copy(h[:], raw)
	case len(legacyHistogramBounds):
		for i, bound := range legacyHistogramBounds {
			h[slices.Index(MQTTHistogramBounds[:], bound)] = raw[i]
		}
	default:
		unknownBucketLayoutOnce.Do(func() {
			slog.Default().Warn("machmqtt histogram bucket array has an unrecognised length; "+
				"its buckets are left empty (a newer broker? upgrade the dashboard)",
				"len", len(raw), "supported", MQTTHistogramBucketCount)
		})
	}
	return nil
}

var unknownBucketLayoutOnce sync.Once

// bucketsCumulativeToRaw differences an in-place cumulative bucket series into
// the raw per-bucket counts the push path carries. Observations above the last
// bound live only in the histogram's _count, in both representations, so the
// last bucket is never back-filled from the +Inf series.
//
// A cumulative series never decreases, so a bound reading below its predecessor
// is one the exposition did not render — an older broker has no 25 ms bound —
// or an inconsistent scrape. Carrying the previous count forward gives that
// bucket zero observations and leaves the next bucket's count exact; clamping
// only the negative difference would instead hand the missing bucket's
// observations to the next bound.
func bucketsCumulativeToRaw(cum *MQTTHistogramBuckets) {
	for i := 1; i < len(cum); i++ {
		cum[i] = max(cum[i], cum[i-1])
	}
	for i := len(cum) - 1; i > 0; i-- {
		cum[i] -= cum[i-1]
	}
}
