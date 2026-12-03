# TODO

## Intent

Build skoed: a self-hosted DNS filtering and parental control solution with multi-node sync, web UI, and container-native deployment. Foundation artifacts are now validated; proceeding with BDD-First delivery starting at Milestone 1.

## Preconditions
- [x] AGENTS_MODE: standard (default — .env absent)
- [x] PROBLEM_STATEMENT.md validated by UoR
- [x] UBIQUITOUS_LANGUAGE.md validated by UoR
- [x] GLOBAL_TECHNICAL_ARCHITECTURE.md validated by UoR
- [x] ROADMAP.md validated by UoR
- [ ] IMPLEMENTATION_PLAN.md created

## Milestone index

Legend: ✅ shipped · 🔄 active · ⬜ planned

| ID | Title | Status | Tag | Demo | Spec(s) | Tests |
|----|-------|--------|-----|------|---------|-------|
| M1 | Single Node Foundation | ✅ | — | [note](demos/m1/DEMO_NOTE.md) | [dns-fwd](specs/functional/dns-query-forwarding.feature) · [block](specs/functional/domain-blocking.feature) · [allowlist](specs/functional/allowlist-management.feature) · [local-dns](specs/functional/local-dns-entry-management.feature) · [qlog](specs/functional/query-log.feature) · [config](specs/functional/config-import-export.feature) · [auth](specs/functional/web-ui-authentication.feature) · [dnssec](specs/functional/dnssec-transparent-proxy.feature) · [dual-stack](specs/functional/dual-stack-dns.feature) · [root-dns](specs/functional/root-dns-resolution.feature) | [dns](tests/acceptance/dns_engine_test.go) · [filter](tests/acceptance/filtering_test.go) · [local](tests/acceptance/local_dns_test.go) · [qlog](tests/acceptance/query_log_test.go) · [config](tests/acceptance/config_test.go) · [auth](tests/acceptance/auth_test.go) |
| M2 | Multi-Node Cluster (Raft) | ✅ | — | [note](demos/m2/DEMO_NOTE.md) | [enroll](specs/functional/node-enrollment.feature) · [sync](specs/functional/cluster-config-sync.feature) · [failover](specs/functional/leader-failover.feature) · [status](specs/functional/cluster-status.feature) | [enroll](tests/acceptance/enrollment_test.go) · [sync](tests/acceptance/sync_test.go) · [failover](tests/acceptance/failover_test.go) · [status](tests/acceptance/cluster_status_test.go) |
| M2.5 | Helm Chart | ✅ | — | [note](demos/m2.5/DEMO_NOTE.md) | [helm](specs/functional/helm-chart-deployment.feature) | [helm](tests/acceptance/helm_test.go) |
| M2.6 | Web UI | ✅ | — | [note](demos/m2.6/DEMO_NOTE.md) | [ui](specs/functional/web-ui.feature) · [ui-m3](specs/functional/web-ui-m3.feature) | _(screenshot tests in web/)_ |
| M3 | Parental Control + DoH/DoT Detection | ✅ | — | [note](demos/m3/DEMO_NOTE.md) · [themes](demos/m3/themes-cluster.md) · [ui](demos/m3/web-ui.md) | [profiles](specs/functional/per-client-profiles.feature) · [categories](specs/functional/category-blocking.feature) · [schedules](specs/functional/schedule-rules.feature) · [safesearch](specs/functional/safesearch.feature) · [doh-detect](specs/functional/doh-detection.feature) | [profiles](tests/acceptance/profiles_test.go) · [categories](tests/acceptance/categories_test.go) · [safesearch](tests/acceptance/safesearch_test.go) |
| M3.5 | Per-Client DoH Surfacing + Firewall Recipes | ✅ | — | [note](demos/m3.5/DEMO_NOTE.md) | [doh-status](specs/functional/per-client-doh-status.feature) · [fw-gen](specs/functional/firewall-rule-generator.feature) · [fw-ui](specs/functional/firewall-rules-web-ui.feature) · [resolver-db](specs/functional/doh-resolver-ip-database.feature) | [doh-status](tests/acceptance/client_doh_status_test.go) · [fw-gen](tests/acceptance/firewall_rule_generator_test.go) · [fw-ui](tests/acceptance/firewall_rules_web_ui_test.go) · [resolver-db](tests/acceptance/doh_resolver_database_test.go) |
| M3.6 | DHCP Integration + Anti-Spoof Detection | ✅ | — | [note](demos/m3.6/DEMO_NOTE.md) | [connectors](specs/functional/dhcp-connectors.feature) · [identity](specs/functional/dhcp-client-identity.feature) · [spoof](specs/functional/dhcp-spoof-detection.feature) | [connectors](tests/acceptance/dhcp_connectors_test.go) · [identity](tests/acceptance/dhcp_client_identity_test.go) · [spoof](tests/acceptance/dhcp_spoof_detection_test.go) |
| M4 | DoH/DoT Server + ACME | ✅ | — | [note](demos/m4/DEMO_NOTE.md) · [acme](demos/m4/acme.md) | [doh-dot](specs/functional/doh-dot-server.feature) · [acme](specs/functional/acme-tls.feature) | [doh](tests/acceptance/doh_server_test.go) · [acme](tests/acceptance/acme_tls_test.go) |
| M4.5 | API Documentation Browser | ✅ | — | [note](demos/m4.5/DEMO_NOTE.md) | [api-docs](specs/functional/api-docs-browser.feature) | [api-docs](tests/acceptance/api_docs_test.go) |
| M4.6 | HTTPS Management API | ✅ | — | [note](demos/m4.6/DEMO_NOTE.md) | [mgmt-https](specs/functional/management-api-https.feature) | [mgmt-https](tests/acceptance/management_api_https_test.go) |
| M4.7 | DNS Cache Controls | ✅ | — | [note](demos/m4.7/DEMO_NOTE.md) | [cache](specs/functional/dns-cache-controls.feature) | [cache](tests/acceptance/dns_cache_controls_test.go) |
| M5.1 | Prometheus `/metrics` | ✅ | — | [note](demos/m5/m5.1.md) | [prom](specs/functional/prometheus-metrics.feature) | [prom](tests/acceptance/prometheus_metrics_test.go) |
| M5.2 | Audit Log | ✅ | — | [note](demos/m5/m5.2.md) | [audit](specs/functional/audit-log.feature) | [audit](tests/acceptance/audit_log_test.go) |
| M5.3 | Encrypted Cluster Mesh (mTLS) | ✅ | — | [note](demos/m5/m5.3.md) | [mesh](specs/functional/encrypted-cluster-mesh.feature) | [mesh](tests/acceptance/encrypted_mesh_test.go) |
| M5.4 | Automated Blocklist Refresh | ✅ | — | [note](demos/m5/m5.4.md) | [refresh](specs/functional/automated-blocklist-refresh.feature) | [refresh](tests/acceptance/blocklist_refresh_test.go) |
| M5.5 | Native Packaging (.deb + Proxmox) | ✅ | — | [note](demos/m5/m5.5.md) | [pkg](specs/functional/native-packaging.feature) | [pkg](tests/acceptance/packaging_test.go) |
| M5.6 | In-place Upgrade (check + banner) | ✅ | — | [note](demos/m5/m5.6.md) | [upgrade](specs/functional/in-place-upgrade.feature) | [upgrade](tests/acceptance/in_place_upgrade_test.go) |
| M5.7 | Multi-architecture Release Builds | ✅ | — | [note](demos/m5/m5.7.md) | [multi-arch](specs/functional/multi-arch-builds.feature) | [pkg](tests/acceptance/packaging_test.go) |
| M5.8 | Documentation Site | ✅ | — | [note](demos/m5/m5.8.md) | [docs](specs/functional/documentation-site.feature) | _(CI docs build)_ |
| M5.9.1 | CLI + TUI (charm-stack) | ✅ | — | [note](demos/m5/m5.9.1.md) | [cli](specs/functional/dblock-cli.feature) | [cli](tests/acceptance/cli_test.go) |
| M5.9.2 | `make dev` SPA hot-reload | ✅ | — | [note](demos/m5/m5.9.2.md) | [make-dev](specs/functional/make-dev.feature) | _(build target)_ |
| M5.9.3 | Docker test cache (go-mod volume) | ✅ | — | [note](demos/m5/m5.9.3.md) | [docker-cache](specs/functional/docker-test-cache.feature) | _(run-in-docker.sh)_ |
| M5.9.4 | Getting Started card + docs page | ✅ | — | [note](demos/m5/m5.9.4.md) | [onboard](specs/functional/getting-started.feature) | _(UI test)_ |
| M5.9.5 | URL tester (CLI + landing page) | ✅ | — | [note](demos/m5/m5.9.5.md) | [url-test](specs/functional/url-tester.feature) | [url](tests/acceptance/url_tester_test.go) |
| M5.9.7 | "Would this domain be blocked?" tester | ✅ | — | [note](demos/m5/m5.9.7.md) | [domain-test](specs/functional/domain-tester.feature) | [domain](tests/acceptance/test_domain_test.go) |
| M6 | Closing the DoH Gap (firewall rules) | ✅ | — | [note](demos/m6/DEMO_NOTE.md) | [fw-gen](specs/functional/firewall-rule-generator.feature) · [fw-ui](specs/functional/firewall-rules-web-ui.feature) · [resolver-db](specs/functional/doh-resolver-ip-database.feature) | [fw-gen](tests/acceptance/firewall_rule_generator_test.go) · [fw-ui](tests/acceptance/firewall_rules_web_ui_test.go) · [doh-db](tests/acceptance/doh_resolver_database_test.go) |
| M6.5 | DHCP Layer-3 Anti-Spoof + Replicated Leases | ✅ | — | [note](demos/m6.5/DEMO_NOTE.md) · [demo](demos/m6.5/demo.sh) | [arp](specs/functional/dhcp-arp-cross-check.feature) · [lease-rep](specs/functional/dhcp-lease-replication.feature) · [dhcpv6](specs/functional/dhcpv6-lease-parsing.feature) · [origin](specs/functional/lease-origin-tagging.feature) | [arp](tests/acceptance/dhcp_arp_cross_check_test.go) · [lease-rep](tests/acceptance/dhcp_lease_replication_test.go) · [dhcpv6](tests/acceptance/dhcpv6_lease_parsing_test.go) · [origin](tests/acceptance/lease_origin_tagging_test.go) |
| M7 | API Token Authentication | ✅ | — | [note](demos/m7/DEMO_NOTE.md) | [tokens](specs/functional/api-token-authentication.feature) | [tokens](tests/acceptance/api_token_test.go) |
| M8 | Encrypted DNS Expansion (DoH3 + DNSCrypt) | ✅ | — | [note](demos/m8/DEMO_NOTE.md) | [enc-dns](specs/functional/encrypted-dns-expansion.feature) | [enc-dns](tests/acceptance/encrypted_dns_expansion_test.go) |
| M9 | Kubernetes Operator | ✅ | — | [note](demos/m9/DEMO_NOTE.md) | [k8s-op](specs/functional/kubernetes-operator.feature) | [k8s-op](tests/acceptance/kubernetes_operator_test.go) |
| M10 | Active-Active Cluster (any-node writes) | ✅ | — | [note](demos/m10/DEMO_NOTE.md) · [demo](demos/m10/demo.sh) | [active-active](specs/functional/active-active-cluster.feature) | [active-active](tests/acceptance/active_active_cluster_test.go) |
| M11 | Distribution & Documentation | ✅ | — | [note](demos/m11/DEMO_NOTE.md) | [pkg-dist](specs/functional/packaging-and-distribution.feature) | [pkg](tests/acceptance/packaging_test.go) |
| M12 | Cluster Join via Web UI + Config Backup | ✅ | — | [note](demos/m12/DEMO_NOTE.md) | [join-ui](specs/functional/cluster-join-webui.feature) · [backup-ui](specs/functional/config-backup-webui.feature) | [join-ui](tests/acceptance/cluster_join_webui_test.go) · [config](tests/acceptance/config_test.go) |
| M13 | Temporary Filtering Pause (break-glass) | ✅ | — | [note](demos/m13/DEMO_NOTE.md) | [pause](specs/functional/filtering-pause.feature) | [pause](tests/acceptance/filtering_pause_test.go) |
| M14 | Block Dynamic-Lease Clients | ✅ | — | [note](demos/m14/DEMO_NOTE.md) · [report](demos/m14/test-report.html) | [block-dyn](specs/functional/profile-block-dynamic-clients.feature) | [block-dyn](tests/acceptance/profile_block_dynamic_test.go) |
| M15 | Test Suite Cleanup + keepalived Reference | ✅ | v0.1.3 | [note](demos/m15/DEMO_NOTE.md) · [report](demos/m15/test-report.html) | [enc-dns](specs/functional/encrypted-dns-expansion.feature) | [enc-dns](tests/acceptance/encrypted_dns_expansion_test.go) · [refresh](tests/acceptance/blocklist_refresh_test.go) |
| M16 | In-place Upgrade Binary Swap | ✅ | v0.1.4 | [note](demos/m16/DEMO_NOTE.md) · [report](demos/m16/test-report.html) | [upgrade](specs/functional/in-place-upgrade.feature) | [upgrade](tests/acceptance/in_place_upgrade_test.go) |
| M17 | Schedule Bindings + Config Export | ✅ | — | [note](demos/m17/DEMO_NOTE.md) | [schedules](specs/functional/schedules.feature) · [shadow](specs/functional/config-shadow-yaml.feature) | [schedules](tests/acceptance/schedules_test.go) · [shadow](tests/acceptance/shadow_yaml_test.go) |
| M18 | Rolling Cluster Upgrade | ✅ | v0.1.5 | [note](demos/m18/DEMO_NOTE.md) · [report](demos/m18/test-report.html) | [rolling-upgrade](specs/functional/rolling-upgrade.feature) | [rolling-upgrade](tests/acceptance/rolling_upgrade_test.go) |
| M19 | Query Log Aggregates + DoH3 test expansion | ✅ | — | [note](demos/m19/DEMO_NOTE.md) · [report](demos/m19/test-report.html) | [qlog-agg](specs/functional/query-log-aggregates.feature) | [qlog-agg](tests/acceptance/query_log_aggregates_test.go) |
| M20 | Cluster Security Hardening (token scoping + node cert rotation) | ✅ | — | [note](demos/m20/DEMO_NOTE.md) · [report](demos/m20/test-report.html) | [sec](specs/functional/cluster-security-hardening.feature) | [sec](tests/acceptance/cluster_security_hardening_test.go) |
| M21 | DNSSEC Validation Mode | ✅ | — | [note](demos/m21/DEMO_NOTE.md) · [report](demos/m21/test-report.html) | [dnssec-val](specs/functional/dnssec-validation-mode.feature) | [dnssec-val](tests/acceptance/dnssec_validation_test.go) |
| M22 | Webhook / Push Alerts | ✅ | — | [note](demos/m22/DEMO_NOTE.md) · [report](demos/m22/test-report.html) | [webhooks](specs/functional/webhooks.feature) | [webhooks](tests/acceptance/webhooks_test.go) |
| M22.5 | Browser Extension — Push Notification Bridge (Firefox + Chrome) | ✅ | — | [note](demos/m22.5/DEMO_NOTE.md) · [report](demos/m22.5/test-report.html) | [ext](specs/functional/browser-extension.feature) | [ext](tests/acceptance/browser_extension_test.go) |
| M23 | Profile Templates | ✅ | — | [note](demos/m23/DEMO_NOTE.md) | [profile-templates](specs/functional/profile-templates.feature) | [profile-templates](tests/acceptance/profile_templates_test.go) |
| M23.5 | Built-in DHCP Server Core | ✅ | — | [note](demos/m23.5/DEMO_NOTE.md) · [report](demos/m23.5/test-report.html) | [dhcp-server](specs/functional/dhcp-server.feature) | [dhcp-server](tests/acceptance/dhcp_server_test.go) |
| M23.6 | DHCP Server Web UI | ✅ | — | [note](demos/m23.6/DEMO_NOTE.md) · [report](demos/m23.6/test-report.html) · [enterprise](demos/m23.6/enterprise/test-report.html) | (in dhcp-server.feature) | [dhcp-webui](tests/acceptance/dhcp_server_webui_test.go) |
| M24 | Encrypted DNS (DoT/DoH upstream) | ✅ | — | [note](demos/m24/DEMO_NOTE.md) · [report](demos/m24/test-report.html) | [enc-upstream](specs/functional/encrypted-dns-upstream.feature) | [enc-upstream](tests/acceptance/encrypted_dns_upstream_test.go) |
| M27 | Per-Profile Allowlists (full) | ✅ | v0.2.2 | [note](demos/m27/DEMO_NOTE.md) · [report](demos/m27/test-report.html) | [per-profile-allowlists](specs/functional/per-profile-allowlists.feature) | [per-profile-allowlists](tests/acceptance/per_profile_allowlist_test.go) |
| M26 | Custom Block Page | ✅ | — | [note](demos/m26/DEMO_NOTE.md) · [report](demos/m26/test-report.html) | [custom-block-page](specs/functional/custom-block-page.feature) | [custom-block-page](tests/acceptance/custom_block_page_test.go) |
| M29 | Live Query Stream | ✅ | v0.2.4 | [note](demos/m29/DEMO_NOTE.md) · [report](demos/m29/test-report.html) | [live-query-stream](specs/functional/live-query-stream.feature) | [live-query-stream](tests/acceptance/live_query_stream_test.go) |
| M30 | DHCP Persistence + DHCPv6 | ✅ | v0.2.5 | [note](demos/m30/DEMO_NOTE.md) · [report](demos/m30/test-report.html) | [dhcp-persistence](specs/functional/dhcp-persistence.feature) | [dhcp-persistence](tests/acceptance/dhcp_persistence_test.go) |
| M30.5 | Custom Filtering Rules (Regex + Exact) | ✅ | v0.2.5 | [note](demos/m30.5/DEMO_NOTE.md) · [report](demos/m30.5/test-report.html) | [custom-filtering-rules](specs/functional/custom-filtering-rules.feature) | [custom-rules](tests/acceptance/custom_rules_test.go) |
| M31 | Backup Hardening | ✅ | — | [note](demos/m31/DEMO_NOTE.md) · [report](demos/m31/test-report.html) | [backup-hardening](specs/functional/backup-hardening.feature) | [backup-hardening](tests/acceptance/backup_hardening_test.go) |
| M32 | Per-Domain Upstream Routing | ✅ | — | [note](demos/m32/DEMO_NOTE.md) | [per-domain-upstream-routing](specs/functional/per-domain-upstream-routing.feature) | [per-domain-upstream-routing](tests/acceptance/per_domain_upstream_routing_test.go) |
| M33 | Block Page Enhancements | ✅ | — | [note](demos/m33/DEMO_NOTE.md) · [report](demos/m33/test-report.html) | [block-page-enhancements](specs/functional/block-page-enhancements.feature) | [block-page-enhancements](tests/acceptance/block_page_enhancements_test.go) |
| M34 | Certificate Management | ✅ | v0.2.7-2 | [note](demos/m34/DEMO_NOTE.md) | [certificate-management](specs/functional/certificate-management.feature) | [certificate-management](tests/acceptance/certificate_management_test.go) |
| M34.5 | Configurable Session Timeout | ✅ | — | [note](demos/m345/DEMO_NOTE.md) · [report](demos/m345/test-report.html) | [session-timeout](specs/functional/session-timeout.feature) | [session-timeout](tests/acceptance/session_timeout_test.go) |
| M35 | Filtering Pause Enhancements | ✅ | v0.4.0 | [note](demos/m35/DEMO_NOTE.md) · [report](demos/m35/test-report.html) | [filtering-pause-enhancements](specs/functional/filtering-pause-enhancements.feature) | [filtering-pause-enhancements](tests/acceptance/filtering_pause_enhancements_test.go) |
| M35.5 | Named Device Registry | ✅ | — | [note](demos/m355/DEMO_NOTE.md) · [report](demos/m355/test-report.html) | [device-registry](specs/functional/named-device-registry.feature) | [device-registry](tests/acceptance/device_registry_test.go) |
| M36 | Allowlist Scheduling + Per-Entry Metadata | ✅ | v0.3.3 | [note](demos/m36/DEMO_NOTE.md) · [report](demos/m36/test-report.html) | — | — |
| M37 | Schedule Binding Web UI + Bulk Operations | ✅ | v0.3.3 | [note](demos/m37/DEMO_NOTE.md) · [report](demos/m37/test-report.html) | — | — |
| M38 | Per-Profile DNSSEC Policy | ✅ | v0.3.3 | [note](demos/m38/DEMO_NOTE.md) · [report](demos/m38/test-report.html) | — | — |
| M39 | Prometheus Histograms + Grafana | ✅ | v0.3.3 | [note](demos/m39/DEMO_NOTE.md) · [report](demos/m39/test-report.html) | — | — |
| M41 | Cluster-wide Live Query Stream | ✅ | v0.3.4 | [note](demos/m41/DEMO_NOTE.md) · [report](demos/m41/test-report.html) | [cluster-stream](specs/functional/cluster-wide-live-query-stream.feature) | [cluster-stream](tests/acceptance/cluster_wide_stream_test.go) |
| M42 | Query Log Stream Enhancements (Backfill + WebSocket) | ✅ | v0.3.4 | [note](demos/m42/DEMO_NOTE.md) · [report](demos/m42/test-report.html) | [stream-enh](specs/functional/query-log-stream-enhancements.feature) | [stream-enh](tests/acceptance/query_log_stream_enhancements_test.go) |
| M43 | DNSSEC Detail on Query Stream | ✅ | v0.3.4 | [note](demos/m43/DEMO_NOTE.md) · [report](demos/m43/test-report.html) | [dnssec-stream](specs/functional/dnssec-detail-query-stream.feature) | [dnssec-stream](tests/acceptance/dnssec_detail_stream_test.go) |
| M44 | Webhook Reliability | ⬜ | — | — | — | — |
| M45 | API Token Enhancements | ⬜ | — | — | — | — |
| M46 | High-Cardinality Metrics | ⬜ | — | — | — | — |
| M47 | Upgrade Experience | ⬜ | — | — | — | — |
| M50 | Hardening & Technical Debt | 🔄 | — | — | [audit](SECURITY_AUDIT.md) · [blocklist-content](specs/functional/blocklist-content-distribution.feature) | — |

## M12 tasks

- [x] M12 — functional spec: `specs/functional/cluster-join-webui.feature` (5 FSIDs) — 2026-06-12
- [x] M12 — UoR validated functional spec — 2026-06-12
- [x] M12 — functional spec: `specs/functional/config-backup-webui.feature` (3 FSIDs) — 2026-06-12
- [x] M12 — UoR validated functional spec — 2026-06-12
- [x] M12 — technical spec: `POST /api/v1/node/join-cluster` added to `specs/technical/management-api.openapi.yaml` (TS-ClusterJoinWebUi) — 2026-06-12
- [x] M12 — technical spec: export/import endpoints updated with FS-ConfigBackupWebUi* links — 2026-06-12
- [x] M12 — acceptance tests: `tests/acceptance/cluster_join_webui_test.go` (5 tests) — 2026-06-12
- [x] M12 — acceptance tests: `tests/acceptance/config_test.go` extended (3 tests) — 2026-06-12
- [x] M12 — all 8 acceptance tests green — 2026-06-12
- [x] M12 — implementation: `POST /api/v1/node/join-cluster` handler, `Cluster.ResetRaftForJoin()` — 2026-06-12
- [x] M12 — implementation: `exportShape` struct (credentials stripped from backup) — 2026-06-12
- [x] M12 — implementation: `Cluster.vue` join panel (single-node mode only) — 2026-06-12
- [x] M12 — implementation: `Settings.vue` config backup section — 2026-06-12
- [x] M12 — committed: `99ed32a` on `feature/cluster-join-config-backup-ui` — 2026-06-12
- [x] M12 — refactoring phase — implementation is clean, no behavior changes needed — 2026-06-12
- [x] M12 — all 8 acceptance tests green in Docker — 2026-06-12
- [x] M12 — demo note: `demos/m12/DEMO_NOTE.md` — 2026-06-12
- [x] M12 — CI green — runs on master push — 2026-06-12
- [x] M12 — UoR demo validation — confirmed on Proxmox cluster — 2026-06-12
- [x] M12 — merged to master at 87bb02a — 2026-06-12

## M26 tasks — Custom Block Page

- [x] M26 — functional spec: `specs/functional/custom-block-page.feature` (7 FSIDs) — 2026-06-23
- [x] M26 — technical spec: `specs/technical/custom-block-page.md` (TS-CustomBlockPage) — 2026-06-23
- [x] M26 — acceptance tests: `tests/acceptance/custom_block_page_test.go` (7 tests) — 2026-06-23
- [x] M26 — implementation: config.BlockPageConfig, PolicyRedirect DNS handler, blockpage.Server, PATCH /api/v1/blockpage, GET /api/v1/blockpage, cluster store persistence, web UI Settings block page section — 2026-06-23
- [x] M26 — all 7 acceptance tests green — 2026-06-23
- [x] M26 — demo note + test report: `demos/m26/` — 2026-06-23

## M24 tasks

- [x] M24 — functional spec written: `specs/functional/encrypted-dns-upstream.feature` (11 FSIDs) — 2026-06-23
- [x] M24 — technical spec: `specs/technical/encrypted-dns-upstream.md` (TS-EncryptedDnsUpstream) — 2026-06-23
- [x] M24 — acceptance tests: `tests/acceptance/encrypted_dns_upstream_test.go` (11 tests) — 2026-06-23
- [x] M24 — implementation: DoT forwarder, DoH forwarder (POST + GET), mixed fallback, scheme validation in config + PATCH handler — 2026-06-23
- [x] M24 — all 11 acceptance tests green, full suite (441+ tests) green — 2026-06-23
- [x] M24 — refactoring phase complete — 2026-06-23
- [x] M24 — demo note + screenshots + test report: `demos/m24/` — 2026-06-23
- [x] M24 — UoR demo validation — 2026-06-23
- [x] M24 — merged to master at d14e828, released v0.2.1 — 2026-06-23

## Current tasks

- [x] M10 — functional spec written: `specs/functional/active-active-cluster.feature` (7 FSIDs) — 2026-06-09
- [x] M10 — UoR validated functional spec — 2026-06-09
- [x] M10 — technical spec written: `specs/technical/active-active-cluster.md` (TS-ActiveActiveCluster) — 2026-06-09
- [x] M10 — acceptance tests written: `tests/acceptance/active_active_cluster_test.go` (5 pass + 2 skip stubs) — 2026-06-09
- [x] M10 — implementation done: `WriteForwardMiddleware`, `NodeID()`, `CommitIndex()`, `IsLeader()`, handler redirects removed — 2026-06-09
- [x] M10 — refactoring phase: removed clusterWriteAdapter (~75 lines), extracted package-level forwardClient + hopByHopHeaders, fixed X-Served-By header dedup in middleware — 2026-06-09
- [x] M10 — demo script: `demos/m10/demo.sh` (3-node cluster, write forwarding verified live) — 2026-06-09
- [x] M10 — demo note written: `demos/m10/DEMO_NOTE.md` — 2026-06-09
- [x] M10 — merged to master — 2026-06-09

## M11 tasks

- [x] M11 — functional spec: `specs/functional/packaging-and-distribution.feature` (10 FSIDs) — 2026-06-10
- [x] M11 — technical spec: `specs/technical/packaging-and-distribution.md` (TS-PackagingAndDistribution) — 2026-06-10
- [x] M11 — acceptance tests: `tests/acceptance/packaging_test.go` (5 pass + 2 skip stubs) — 2026-06-10
- [x] M11 — Alpine APK: goreleaser apk format + `make apk`/`make apk-arm64` — 2026-06-10
- [x] M11 — AUR PKGBUILD: `packaging/aur/PKGBUILD` + `.SRCINFO` + CI sync step — 2026-06-10
- [x] M11 — Helm chart: `charts/skoed/` (Deployment/DaemonSet, PVC, Service, ConfigMap, SA) — 2026-06-10
- [x] M11 — Proxmox script in goreleaser extra_files — 2026-06-10
- [x] M11 — CI updated: `dblock-*` branches, helm-lint job, docs build job, apk packaging step — 2026-06-10
- [x] M11 — Release workflow: Helm OCI publish, AUR sync, docs dispatch — 2026-06-10
- [x] M11 — README.md rewrite (badges, quickstart, feature list, install matrix, cluster quickstart) — 2026-06-10
- [x] M11 — All 15 doc stubs filled: docker, kubernetes, cluster ops, all configuration pages, all operations pages, all reference pages — 2026-06-10
- [x] M11 — demo note: `demos/m11/DEMO_NOTE.md` — 2026-06-10
- [x] M11 — merged to master — 2026-06-10

- [x] M9 — functional spec written: `specs/functional/kubernetes-operator.feature` (9 FSIDs) — 2026-06-09
- [x] M9 — UoR validated functional spec — 2026-06-09
- [x] M9 — technical spec written: `specs/technical/kubernetes-operator.md` (TS-KubernetesOperator) — 2026-06-09
- [x] M9 — acceptance tests written: `tests/acceptance/kubernetes_operator_test.go` (7 FSIDs + 2 skip stubs) — 2026-06-09
- [x] M9 — implementation done: `apps/skoed-operator/` (controller-runtime v0.19.0, SkoedCluster + SkoedNode CRDs, Helm chart) — 2026-06-09
- [x] M9 — demo note written: `demos/m9/DEMO_NOTE.md` — 2026-06-09
- [x] M9 — merged to master (ab2bd92) — 2026-06-09
- [x] M9 — refactoring phase (removed unused resource import/hack, extracted applyDefaults, dropped unused callAPI body param, added status API log) — 2026-06-09

## Blockers

None.

## M13 tasks

- [x] M13 — ROADMAP.md entry — 2026-06-12
- [x] M13 — functional spec: `specs/functional/filtering-pause.feature` (16 FSIDs, global + per-profile, query log during pause) — 2026-06-12
- [x] M13 — UoR validated functional spec — 2026-06-12
- [x] M13 — technical spec: pause endpoints in `specs/technical/management-api.openapi.yaml` (TS-FilterPause, 6 endpoints, 2 schemas) — 2026-06-12
- [x] M13 — acceptance tests: `tests/acceptance/filtering_pause_test.go` (16 tests, compile green) — 2026-06-12
- [x] M13 — implementation: pause state in config, filter engine short-circuit, API handlers (16/16 acceptance tests green) — 2026-06-12
- [x] M13 — refactoring phase: removed `now2` shadow, clarified sentinel comment — 2026-06-12
- [x] M13 — demo note: `demos/m13/DEMO_NOTE.md` — 2026-06-12
- [x] M13 — UoR demo validation — 2026-06-12
- [x] M13 — merge to master — 2026-06-12

## M14 tasks

- [x] M14 — ROADMAP.md entry — 2026-06-12
- [x] M14 — functional spec: `specs/functional/profile-block-dynamic-clients.feature` (10 FSIDs) — pre-existing
- [x] M14 — acceptance tests: `tests/acceptance/profile_block_dynamic_test.go` (10 tests, skip-stubbed) — pre-existing
- [x] M14 — implementation: block_dynamic_clients field, filter engine wiring, validation, clients API origin/profile_ids
- [x] M14 — all 10 acceptance tests green (no skip stubs)
- [x] M14 — refactoring phase — implementation clean, no changes needed
- [x] M14 — demo note: `demos/m14/DEMO_NOTE.md`
- [x] M14 — UoR demo validation — 2026-06-16
- [ ] M14 — merge to master

## M15 tasks

### M15-A — Test suite cleanup + Alt-Svc
- [x] M15 — functional spec: `FS-Doh3AltSvcAdvertised`, `FS-Doh3AltSvcAbsentWhenDisabled` added to `specs/functional/encrypted-dns-expansion.feature` — 2026-06-16
- [x] M15 — UoR validated functional spec — 2026-06-16 (inline, scope approved)
- [x] M15 — technical spec: Alt-Svc header behavior added to `specs/technical/encrypted-dns-expansion.md` (section 10) — 2026-06-16
- [x] M15 — acceptance tests: `TestDoh3AltSvcAdvertised`, `TestDoh3AltSvcAbsentWhenDisabled` in `tests/acceptance/encrypted_dns_expansion_test.go` — 2026-06-16
- [x] M15 — test fix: `tests/acceptance/blocklist_refresh_test.go` — `SKOED_TEST_MODE=1` + accept "unchanged" on initial refresh — 2026-06-16
- [x] M15 — test fix: `tests/acceptance/doh_resolver_database_test.go` — `SKOED_TEST_MODE=1` on timing-sensitive tests — 2026-06-16
- [x] M15 — implementation: Alt-Svc header in `apps/skoed/internal/dns/encrypted.go:handleDoH` — 2026-06-16
- [x] M15 — all altered acceptance tests green (6/6 refresh, 2/2 Alt-Svc) — 2026-06-16

### M15-C — keepalived reference (BDD-exempt, logged in LOGS.md)
- [x] M15 — keepalived: `deploy/keepalived/keepalived.conf.template` + `deploy/keepalived/skoed-health.sh` — 2026-06-16
- [x] M15 — keepalived: `docs/src/cluster/keepalived.md` page + SUMMARY.md entry — 2026-06-16
- [x] M15 — keepalived: real-env deployment on CT301/302/303 — VIP 10.0.0.10 — failover PASS — 2026-06-16
- [x] M15 — keepalived: fixed 5 provisioning bugs (pre-destroy, Bearer auth, health field, curl missing, api_address) — 2026-06-16
- [x] M15 — keepalived: `docs/src/cluster/keepalived.md` corrected (eth0, curl prereq, api_address req) — 2026-06-16

### M15 completion
- [x] M15 — refactoring phase — no refactoring needed (changes are minimal) — 2026-06-16
- [x] M15 — demo note: `demos/m15/DEMO_NOTE.md` updated with real-env keepalived results — 2026-06-16
- [x] M15 — test report: `demos/m15/test-report.html` + `docs/src/releases/m15-test-report.html` — 2026-06-16
- [x] M15 — UoR demo validation — 2026-06-16
- [x] M15 — merge to master — 2026-06-16 (merged at 299b341)
- [x] M15 — tag v0.1.3 pushed — GitHub Release pending (gh CLI unavailable, create via web UI)

## M16 tasks — In-place Upgrade Binary Swap (branch: `feature/m16-upgrade-binary-swap`)

**Scope (UoR-approved 2026-06-16):** Make `POST /api/v1/upgrade/start` actually download
and swap the binary. No cosign (`require_signature: false`). No rolling cluster-aware
upgrade (non-goal for M16). Feed asset URLs use GitHub Releases (`ashmonger/skoed`).

### M16 specs
- [x] M16 — functional spec: add `FS-UpgradeBinarySwap` scenario to `specs/functional/in-place-upgrade.feature` — 2026-06-16
- [x] M16 — UoR validates functional spec — 2026-06-16
- [x] M16 — technical spec: update `specs/technical/in-place-upgrade.md` with swap flow + feed assets field + GitHub Releases URLs — 2026-06-16
- [x] M16 — UoR validates technical spec — 2026-06-16

### M16 tests
- [x] M16 — acceptance test: `TestUpgradeBinarySwap` added, all pending skips removed — 2026-06-16
- [x] M16 — UoR validates acceptance tests — 2026-06-16

### M16 implementation
- [x] M16 — add `Assets map[string]string` to `Feed` + `CheckResult` in `internal/upgrade/checker.go` — 2026-06-16
- [x] M16 — implement `internal/upgrade/swapper.go`: download tar.gz → extract binary → rename over exe — 2026-06-16
- [x] M16 — update `UpgradeStart` handler: full swap + `os.Exit(0)` (skipped in test mode) — 2026-06-16
- [x] M16 — all acceptance tests green (409/409 full suite) — 2026-06-16

### M16 completion
- [x] M16 — refactoring phase: updated package comment in checker.go, simplified zero-value CheckResult — 2026-06-16
- [x] M16 — demo note: `demos/m16/DEMO_NOTE.md` — 2026-06-16
- [x] M16 — test report: `demos/m16/test-report.html` — 2026-06-16
- [x] M16 — UoR demo validation — 2026-06-16
- [x] M16 — merge to master + tag v0.1.4 — 2026-06-16

---

## M17 tasks — Schedule Bindings + Config Export (branch: `feature/m19-schedule-bindings`)

**Scope (UoR-approved 2026-06-16):**
- `GET /api/v1/schedules/{id}/bindings` — list profiles/clients currently bound to a schedule
- Write schedules to `config.yaml` via `ShadowWriter` (currently schedules are bbolt-only)

### M17 specs
- [x] M17 — functional spec: 4 FSIDs in `specs/functional/schedules.feature` — 2026-06-16
- [x] M17 — UoR validates functional spec — 2026-06-16
- [x] M17 — technical spec: GET /bindings + schedule YAML schema in `specs/technical/profiles-and-schedules.md` — 2026-06-16
- [x] M17 — UoR validates technical spec — 2026-06-16

### M17 tests
- [x] M17 — acceptance tests: `TestScheduleBindingsList`, `TestScheduleBindingsListEmpty`, `TestScheduleBindingsListNotFound`, `TestScheduleWrittenToConfigYaml` — 2026-06-16
- [x] M17 — UoR validates acceptance tests — 2026-06-16

### M17 implementation
- [x] M17 — `ListScheduleBindings` handler in `handlers/schedules.go` — 2026-06-16
- [x] M17 — GET route wired in `api/app.go` — 2026-06-16
- [x] M17 — `ShadowWriter.clusterSections` extended with `Schedules` + `ScheduleBindings` — 2026-06-16
- [x] M17 — 4 M17 tests green; full suite (413 tests) green — 2026-06-16

### M17 completion
- [x] M17 — refactoring phase (implementation was already minimal and clean; no changes needed) — 2026-06-16
- [x] M17 — demo note: `demos/m17/DEMO_NOTE.md` — 2026-06-16
- [x] M17 — real-condition test on Proxmox 3-node cluster: 7/7 tests pass (CT 200/201/202, Raft term 5, commit index 26) — 2026-06-16
- [x] M17 — proof captured: all 7 tests pass with actual API responses in test-report.html — 2026-06-16
- [x] M17 — HTML test report: `demos/m17/test-report.html` — 2026-06-16
- [x] M17 — add GET/POST/DELETE /api/v1/schedules/{id}/bindings + Schedule/TimeWindow/ScheduleBinding schemas to management-api.openapi.yaml — 2026-06-17
- [x] M17 — UoR demo validation — 2026-06-17 (18/18 Proxmox tests pass, config export fixed)
- [x] M17 — merge to master — 2026-06-17 (commit 24127e1, CI #31 green)

---

## M18 tasks — Rolling Cluster Upgrade (branch: `feature/m18-rolling-upgrade`)

**Scope (UoR-approved):** Zero-downtime rolling upgrade for multi-node clusters via single API call.
Sequential node upgrade preserving Raft quorum. Adblock format fix.

### M18 specs
- [x] M18 — functional spec: `specs/functional/rolling-upgrade.feature` (6 FSIDs) — 2026-06-18
- [x] M18 — UoR validates functional spec — 2026-06-18
- [x] M18 — technical spec: upgrade endpoints in `specs/technical/rolling-upgrade.md` (TS-RollingUpgrade) — 2026-06-18
- [x] M18 — UoR validates technical spec — 2026-06-18

### M18 tests
- [x] M18 — acceptance tests: `tests/acceptance/rolling_upgrade_test.go` (6 tests) — 2026-06-18
- [x] M18 — UoR validates acceptance tests — 2026-06-18

### M18 implementation
- [x] M18 — `POST /api/v1/upgrade/node-start` handler (`handlers/upgrade.go`) — cluster-internal, bypasses WriteForwardMiddleware — 2026-06-18
- [x] M18 — `POST /api/v1/cluster/upgrade/apply` handler (`handlers/cluster_upgrade.go`) — rolling goroutine — 2026-06-18
- [x] M18 — `GET /api/v1/cluster/upgrade/status` handler — in_progress, pending_nodes, completed_nodes, failed_node — 2026-06-18
- [x] M18 — routes wired in `api/app.go` — 2026-06-18
- [x] M18 — adblock format fix: `filter/blocklist.go` parseByFormat maps "adblock" → ParseAskoed — 2026-06-18
- [x] M18 — OpenAPI: upgrade endpoints in `specs/technical/management-api.openapi.yaml` — 2026-06-18
- [x] M18 — 6/6 acceptance tests green — 2026-06-18

### M18 real-environment validation (Proxmox 3-node cluster)
- [x] M18 — Proxmox: Alpine CT 201 init script updated to supervisor="supervise-daemon" — 2026-06-18
- [x] M18 — Proxmox: Debian CT 200/202 binary moved to /var/lib/skoed/bin/ with symlink, Restart=always — 2026-06-18
- [x] M18 — Proxmox: rolling upgrade completed (15s, skoed-1→skoed-3→skoed-2) — 2026-06-18
- [x] M18 — Proxmox: DNS filtering verified on kids/adults/IoT profiles post-upgrade — 2026-06-18

### M18 completion
- [x] M18 — refactoring phase: removed debug log.Printf statements from cluster_upgrade.go — 2026-06-18
- [x] M18 — demo note: `demos/m18/DEMO_NOTE.md` — 2026-06-18
- [x] M18 — test report: `demos/m18/test-report.html` — 2026-06-18
- [x] M18 — 7 screenshots in `demos/m18/` — 2026-06-18
- [x] M18 — UoR demo validation — 2026-06-18
- [x] M18 — merge to master + tag v0.1.5 — 2026-06-18

---

## M34.5 tasks — Configurable Session Timeout (branch: `feature/m345-session-timeout`)

**Scope (UoR-approved):** Configurable web UI session TTL from 30 min to 7 days, persisted cluster-wide via Raft, with expiry enforcement on every authenticated request.

### M34.5 specs
- [x] M34.5 — functional spec: `specs/functional/session-timeout.feature` (6 FSIDs) — 2026-06-30
- [x] M34.5 — UoR validates functional spec — 2026-06-30
- [x] M34.5 — technical spec: `specs/technical/session-timeout.md` (TS-SessionTimeout) — 2026-06-30
- [x] M34.5 — technical spec: `auth.session_timeout_seconds` added to Settings schema in `specs/technical/management-api.openapi.yaml` — 2026-06-30
- [x] M34.5 — UoR validates technical spec — 2026-06-30

### M34.5 tests
- [x] M34.5 — acceptance tests: `tests/acceptance/session_timeout_test.go` (10 tests covering all 6 FSIDs) — 2026-06-30
- [x] M34.5 — UoR validates acceptance tests — 2026-06-30

### M34.5 implementation
- [x] M34.5 — `SessionTimeoutSeconds` field in `AuthConfig` (`internal/config/config.go`) — 2026-06-30
- [x] M34.5 — `CmdAuthSetCredentials` payload extended (`internal/cluster/commands.go`) — 2026-06-30
- [x] M34.5 — `importM1Config` writes `SessionTimeoutSeconds` through Raft (`internal/cluster/store.go`) — 2026-06-30
- [x] M34.5 — `GetSettings` returns `auth.session_timeout_seconds` with default-for-zero (28800) (`handlers/settings.go`) — 2026-06-30
- [x] M34.5 — `UpdateSettings` PATCH validates 1–604800 range and persists via Raft — 2026-06-30
- [x] M34.5 — `CreateSession` reads TTL from live config at login time (`internal/api/app.go`, `internal/api/session.go`) — 2026-06-30
- [x] M34.5 — `sessionTTLFromSeconds` helper + `defaultSessionTTL=8h` (`internal/api/session.go`) — 2026-06-30
- [x] M34.5 — Settings.vue: session timeout selector (6 presets: 30m/1h/4h/8h/24h/7d) + save — 2026-06-30
- [x] M34.5 — `AuthSettings` interface in `web/src/api/types.ts` — 2026-06-30
- [x] M34.5 — Infrastructure fix: `SnapshotThreshold=64` + `SnapshotInterval=30s` in `internal/cluster/raft.go` (root cause: default 8192 threshold prevented snapshots, causing 30-second full log replay on restart) — 2026-06-30

### M34.5 validation
- [x] M34.5 — all acceptance tests green — 2026-06-30
- [x] M34.5 — refactoring phase — implementation clean; debug logging removed from store.go — 2026-06-30
- [x] M34.5 — Proxmox 3-node cluster validation: 19/19 checks pass (default, PATCH, expiry enforcement, validation, replication, follower forwarding, restart persistence all 3 nodes) — 2026-06-30
- [x] M34.5 — screenshots: `demos/m345/ss-345-0[1-4]-*.png` — 2026-06-30
- [x] M34.5 — test report: `demos/m345/test-report.html` — 2026-06-30
- [x] M34.5 — demo note: `demos/m345/DEMO_NOTE.md` — 2026-06-30
- [ ] M34.5 — UoR demo validation
- [ ] M34.5 — merge to master + tag release

---

## M35 tasks — Filtering Pause Enhancements (branch: `feature/m35-filtering-pause-enhancements`)

### M35 specs
- [x] M35 — functional spec: `specs/functional/filtering-pause-enhancements.feature` (10 FSIDs) — 2026-07-02
- [x] M35 — UoR validates functional spec — 2026-07-02

### M35 tests
- [x] M35 — acceptance tests: `tests/acceptance/filtering_pause_enhancements_test.go` (10 tests covering all 10 FSIDs) — 2026-07-02
- [x] M35 — 10/10 tests pass locally — 2026-07-02

### M35 implementation
- [x] M35 — `ClientIPs []string` + `PauseHistoryEntry` struct in `internal/config/config.go` — 2026-07-02
- [x] M35 — `StartedAt`/`ClientIPs` in `ProfilePauseSetPayload`, `EndedAt` in `ProfilePauseClearPayload`, new `CmdPauseHistoryAppend` + `CmdNewDynamicClientDismiss` commands (`internal/cluster/commands.go`) — 2026-07-02
- [x] M35 — `bucketPauseHistory` + `bucketNewDynamicClients` buckets; FSM handlers for history append/close and dismiss; `GetPauseHistory`, `TrackNewDynamicClient`, `GetNewDynamicClients` helpers (`internal/cluster/store.go`) — 2026-07-02
- [x] M35 — `profilePauseClientIPs` map in filter engine; per-IP pause check (`internal/filter/engine.go`) — 2026-07-02
- [x] M35 — Updated `SetProfilePause` signature; added `GetPauseHistory`, `GetNewDynamicClients`, `DismissNewDynamicClient`, `TrackNewDynamicClient` methods (`internal/cluster/cluster.go`) — 2026-07-02
- [x] M35 — `GetPauseHistory`, `GetNewDynamicClients`, `DismissNewDynamicClient` handlers; updated `FilteringPauseApp` interface (`internal/api/handlers/filtering_pause.go`) — 2026-07-02
- [x] M35 — Updated `BypassApp` interface (`internal/api/handlers/bypass.go`) — 2026-07-02
- [x] M35 — M35 delegation methods + new routes in `internal/api/app.go` — 2026-07-02
- [x] M35 — `runPauseExpiryWatcher` goroutine + `deviceNewHook` tracks new dynamic clients (`cmd/skoed/main.go`) — 2026-07-02

### M35 demo
- [x] M35 — Implementation done, CI local green (10/10) — 2026-07-02
- [x] M35 — Proxmox deploy: v0.3.5-dev, 3/3 nodes in_sync — 2026-07-02
- [x] M35 — Proxmox validation: 14/14 functional + 9/9 replication = 23/23 pass — 2026-07-02
- [x] M35 — Demo artifacts: `demos/m35/` (DEMO_NOTE.md, 4 screenshots, test-report.html) — 2026-07-02
- [x] M35 — UoR validates demo and approves merge — 2026-07-17
- [x] M35 — Security audit follow-up: C-1 (FSM `EndedAt` determinism), H-1 (per-client pause fail-closed), H-4 (durable dismiss tombstone), M-14 (pause-expiry watcher recover/ctx) fixed and tested — 2026-07-17
- [x] M35 — Merged to master (`ef1fcd4` → merge `ee40c89`) and shipped in v0.4.0; upgrade robustness follow-ups in v0.4.1–v0.4.3 — 2026-07-17
- [x] M35 — **Done** — 2026-07-17

---

## M35.5 tasks — Named Device Registry (branch: `feature/m35.5-named-device-registry`)

**Scope (UoR-approved):** Device entity (name, profile, MACs, IPs, hostnames, client-IDs) stored in bbolt `config_devices`; Raft-replicated CRUD; Tier 0 DNS filtering priority; query log enrichment; Devices Web UI replacing Clients page.

### M35.5 specs
- [x] M35.5 — functional spec: `specs/functional/named-device-registry.feature` (9 FSIDs) — 2026-07-01
- [x] M35.5 — UoR validates functional spec — 2026-07-01
- [x] M35.5 — technical spec: `specs/technical/named-device-registry.md` (TS-NamedDeviceRegistry) + OpenAPI devices endpoints — 2026-07-01
- [x] M35.5 — UoR validates technical spec — 2026-07-01

### M35.5 tests
- [x] M35.5 — acceptance tests: `tests/acceptance/device_registry_test.go` (9 tests covering all 9 FSIDs) — 2026-07-01
- [x] M35.5 — UoR validates acceptance tests — 2026-07-01

### M35.5 implementation
- [x] M35.5 — `Device` struct in `internal/config/config.go` — 2026-07-01
- [x] M35.5 — `CmdDeviceUpsert` / `CmdDeviceDelete` Raft commands (`internal/cluster/commands.go`) — 2026-07-01
- [x] M35.5 — `bucketDevices` bbolt bucket + CRUD methods in `internal/cluster/store.go` — 2026-07-01
- [x] M35.5 — Tier 0 device match in DNS handler (`internal/dns/handler.go`): IP, EDNS0 MAC (option 65501), hostname, client-ID — 2026-07-01
- [x] M35.5 — Query log enrichment: `device_name`, `device_id`, `match_source:"device_registry"` — 2026-07-01
- [x] M35.5 — REST handlers: `GET/POST /api/v1/devices`, `GET/PUT/DELETE /api/v1/devices/:id` (`handlers/devices.go`) — 2026-07-01
- [x] M35.5 — Router wiring in `internal/api/router.go` — 2026-07-01
- [x] M35.5 — `Devices.vue` side-panel UI replacing Clients page — 2026-07-01
- [x] M35.5 — Forward-compatibility fix: `fsm.Restore()` calls `store.init()` to re-create missing buckets after snapshot restore — 2026-07-01
- [x] M35.5 — Nil-guard on `bucketDevices` in `Snapshot()` — 2026-07-01

### M35.5 validation
- [x] M35.5 — all 9 acceptance tests green (Docker harness) — 2026-07-01
- [x] M35.5 — refactoring phase complete — implementation clean — 2026-07-01
- [x] M35.5 — Proxmox 3-node cluster validation: 17/17 checks pass (CRUD, replication, DNS Tier 0, query log, snapshot restore, rolling upgrade, UI) — 2026-07-01
- [x] M35.5 — screenshots: `demos/m355/ss-355-0[1-4]-*.png` — 2026-07-01
- [x] M35.5 — test report: `demos/m355/test-report.html` — 2026-07-01
- [x] M35.5 — demo note: `demos/m355/DEMO_NOTE.md` — 2026-07-01
- [ ] M35.5 — UoR demo validation
- [ ] M35.5 — merge to master

---

## M23.5 tasks — Built-in DHCP Server Core

- [x] M23.5 — functional spec: `specs/functional/dhcp-server.feature` (31 FSIDs, 8 groups: enable/disable, DORA, pool options, exhaustion, ARP, static assignments, HA, lease API, web UI) — 2026-06-22
- [x] M23.5 — UoR validated functional spec — 2026-06-22
- [x] M23.5 — technical spec: `specs/technical/dhcp-server.openapi.yaml` (TS-DhcpServer, 6 endpoints, 5 schemas) — 2026-06-22
- [x] M23.5 — acceptance tests: `tests/acceptance/dhcp_server_test.go` (11 API-layer tests, compile green) — 2026-06-22
- [x] M23.5 — implementation: config structs, cluster commands+store+cluster methods, dhcp.Server (UDP 67, leader-owned), API handlers, routes — 2026-06-22
- [x] M23.5 — bug fix: GetDhcpServerSettings omitted StaticAssignments → UpdateConfig populated empty static leases; fixed by merging in cluster.go — 2026-06-22
- [x] M23.5 — refactoring phase — implementation clean; bug fix was minimal, no further changes — 2026-06-22
- [x] M23.5 — build binary (CGO_ENABLED=0, make build) — 2026-06-22
- [x] M23.5 — deploy to Proxmox 3-node cluster (CT 200/201/202) — fresh Alpine LXC from template — 2026-06-22
- [x] M23.5 — Docker acceptance tests: 441 pass / 0 fail / 33 skip — 2026-06-22
- [x] M23.5 — Proxmox real-condition DHCP validation: DORA ✅, static assignment ✅, leader failover ✅ — 2026-06-22
- [x] M23.5 — screenshots + demo note in `demos/m23.5/` — 2026-06-22
- [ ] M23.5 — UoR demo validation
- [ ] M23.5 — merge to master

## M30.5 tasks — Custom Filtering Rules (Regex + Exact)

- [x] M30.5 — functional spec: `specs/functional/custom-filtering-rules.feature` (8 FSIDs) — 2026-06-24
- [x] M30.5 — UoR validated functional spec — 2026-06-24
- [x] M30.5 — technical spec: `specs/technical/custom-regex-rules.md` (TS-CustomRules) — 2026-06-24
- [x] M30.5 — acceptance tests: `tests/acceptance/custom_rules_test.go` (8 tests) — 2026-06-24
- [x] M30.5 — all 8 acceptance tests green — 2026-06-24
- [x] M30.5 — implementation: `internal/filter/custom_rules.go`, `CmdCustomRulesSet` Raft command, `GET`+`PUT /api/v1/custom-rules`, CustomRules.vue web UI, Shell.vue nav entry, router — 2026-06-24
- [x] M30.5 — refactoring phase — implementation clean, no behavior changes — 2026-06-24
- [x] M30.5 — Proxmox validation: regex block/allow, cluster replication, 422 rejection — 2026-06-24
- [x] M30.5 — screenshots + demo note + test report: `demos/m30.5/` — 2026-06-24
- [ ] M30.5 — UoR demo validation
- [ ] M30.5 — merge to master (pending M30 merge first)

## v0.4.3 validation defects — Alpine privileges (branch: `work/fix/alpine-privileges`)

Direct fix under the Rule 14 exception in
`decisions/20260917-DirectFixForValidationDefects.md`, so there is no
functional spec in front of it.

- [x] Alpine — OpenRC service runs as `skoed:skoed` with an ambient
  `CAP_NET_BIND_SERVICE` instead of `command_user="root"` — 2026-09-17
- [x] Alpine — binary, data dir and log dir handed to `skoed` after
  `pct push`, with the .deb's 0700/0750 modes — 2026-09-17
- [x] Alpine — validated on CT 201 of the live cluster: daemon runs as uid
  100, binds :53 and :8080, answers DNS, keeps the capability across a
  binary swap and a container reboot — 2026-09-17
- [ ] Alpine — retroactive functional spec with `@fsid` scenarios for the
  privilege model (owed by the exception)
- [ ] Alpine — demo note and UoR validation

## v0.4.3 validation defects — blocklist create (branch: `feature/blocklist-create-validation`)

Direct fix under the same Rule 14 exception
(`decisions/20260917-DirectFixForValidationDefects.md`), so there is no
functional spec in front of it either.

- [x] API — a create with no `source.type`, or one that is neither `url`
  nor `inline`, is refused with 400 and stores nothing — 2026-09-17
- [x] API — an inline create is counted after parsing, so entries that are
  only whitespace or comments are refused and `domain_count` reports what
  the engine loads — 2026-09-17
- [x] Demos and seeders — `demos/m10`, `scripts/shoot-m5.9.7.sh` and
  `web/shoot-m5.mjs` send the contract shape, so they no longer create
  blocklists the daemon refuses — 2026-09-17
- [ ] API — retroactive functional spec with `@fsid` scenarios for the
  create contract (owed by the exception)
- [ ] API — demo note and UoR validation

## M50 tasks — Blocklist content distributed by the leader (branch: `feature/m50-node-local-blocklists`)

Found on the home cluster on 2026-11-25: 511k replicated domains, a 1.8 GB
`raft-log.bolt` and an OOM loop. Decision:
`decisions/20261125-LeaderDistributedBlocklistContent.md`.

- [x] M50 — live mitigation: CTs 666 and 667 raised 512 MB → 2048 MB — 2026-11-25
- [x] M50 — functional spec: `specs/functional/blocklist-content-distribution.feature` (16 FSIDs) — 2026-11-25
- [x] M50 — UoR validated functional spec — 2026-11-25
- [x] M50 — technical spec: `specs/technical/blocklist-content-distribution.md` (TS-BlocklistContentDistribution) + `management-api.openapi.yaml` — 2026-11-25
- [x] M50 — UoR validated technical spec (blocklist content distribution + peer mTLS) — 2026-11-25
- [x] M50 — peer HTTP over mTLS (FS-MtlsInternalApiHTTPS), no plain-HTTP
  fallback, unpinnable node IDs refused with mTLS on — merged at 4df4e71 — 2026-11-25
- [ ] M50 — enable `node.cluster.mtls.enabled` on the home cluster
- [ ] Tooling — `tools/traceability/traceability_check.sh` only recognizes
  JavaScript `it(`/`test(` calls, so it reports every FSID covered by a Go
  acceptance test as MISSING (118 on this branch, 102 on master)
- [x] M50 — acceptance tests: `blocklist_content_distribution_test.go` (13),
  `raft_log_bounds_test.go` (3), `encrypted_mesh_test.go`
  (FS-MtlsInternalApiHTTPS), helpers in `m50_harness_test.go`; 3 review
  cycles, merged at 7904a1a. Run on a test CT against today's binary:
  2 pass (regression checks), 15 fail because the feature is missing — 2026-11-25
- [x] M50 — UoR validated acceptance tests — 2026-11-25
- [x] M50 — test follow-ups: `iptables -w`; upgrade test re-checks blocking — 2026-11-25
- [ ] API — the audit middleware reads at most 8 KB of every write body and
  passes only that on (`apps/skoed/internal/api/audit_middleware.go:34-39`),
  so any JSON write over 8 KB fails with 400 "invalid JSON" (e.g. an inline
  blocklist of more than about 250 domains); needs its own spec
- [ ] Tooling — `gofmt -l` lists 35 files under `tests/acceptance` that
  were already unformatted on master
- [x] M50 — implementation: 4 review cycles (the 4th under
  `decisions/20261125-M50FourthCycle.md`), merged at 993a997. Full suite
  on test CT 101: 599 pass, 32 skip, 1 known flake
  (TestLeaseReplLeasesEndpointExposesSnapshot, passes 3/3 alone);
  `go test -race ./...` clean; no "address already in use" — 2026-11-25
- [x] DNS — the plain DNS server could start twice at boot and crash a
  joining node; fixed under `decisions/20261125-DirectFixDnsServerDoubleStart.md` — 2026-11-25
- [ ] DNS — retroactive functional scenario owed by that exception: a node
  joining a cluster starts its DNS listener once
- [x] M50 — merged to master (PR #1 cf20da2, with Go 1.27 PR #2 01311e7), CI green; released as v0.5.0 (release run 41; run 40 failed while uploading the assets and the tag was re-pushed) — 2026-11-25
- [ ] M50 follow-ups (MINOR, from review, not blocking):
  * legacy attempt record survives two leader changes around a gate loss
    (`refresh/scheduler.go`); tie the attempt to `Content.SHA256`
  * an empty legacy download is recorded as "unchanged" while the stored
    version still holds the old domains
  * `raft compact`: print both sizes when the final directory fsync fails
  * test gaps: tick-level `clearLegacyAttempt`, a `Rebuild` during the boot
    builder, mtls-bootstrap refusal with mTLS off, holder port release
  * `LeaderMainAPIAddress` read twice in the refresh handler (tiny window
    for a 409 with an empty leader address)
  * node IDs that differ only by case or a trailing dot verify each
    other's leaves; join has no duplicate-ID check
- [x] mTLS — Raft over mTLS between real hosts: the Raft dial sets
  `ServerName` to the peer's node ID, `ResetRaftForJoin` keeps TLS, and a
  web-UI join installs the leader's CA and leaf
  (`decisions/20261126-MtlsServerNameByNodeId.md`, FS-ClusterJoinWebUiMtls);
  validated with three Proxmox containers on separate LAN addresses,
  `demos/mtls-cross-host/DEMO_NOTE.md` — 2026-11-26
- [ ] Cluster — a join that adds a voter which cannot be reached leaves a
  2-voter cluster without a leader
- [ ] Cluster — a joining node with an empty bootstrap token silently starts
  its own single-node cluster
- [ ] Cluster — the used `bootstrap:` token stays in config.yaml and every
  start logs "detected cluster seed in config.yaml; will migrate after
  bootstrap"
- [ ] Docs — `docs/src/cluster/bootstrap.md` shows `curl -u admin:…`, but
  HTTP Basic auth returns 401; only a Bearer token from `/auth/login` works
- [ ] Cluster — at first start, a node logs `members without capability
  blocklist-content-v1` naming itself (once, before its record is written)
- [ ] Cluster — `cluster_id` is empty in the join responses and in
  `/cluster/status`, and `api_address` reports the listen address
  (`0.0.0.0:8080`) instead of a reachable one
- [ ] DNS — `rebuildDNS` still writes `dnsCache`, `encryptedSrv` and
  `dnscryptSrv` from the FSM goroutine without a lock, and a pre-boot
  rebuild can start DNSCrypt with a handler built before `main` finished
- [x] Perf — memory grows without limit under DNS load (≥ 5,000 qps per
  node): 2 GB containers OOM-killed, 36 kills in the 5-node run; the
  memory is not released after the load stops (2.0 GB and one core busy 45
  min later); throughput capped at about one core. Root cause confirmed
  with pprof: one goroutine per query with no limit, each blocked on a
  bbolt write transaction (`TrackNewDynamicClient` on every query) or on
  the `QueryLog.Append` mutex (a 10,000-entry `copy()` per query); the
  memory is goroutine stacks (`demos/perf-5node-lxc/REPORT.md`) — 2026-11-26
  — fixed by 80dfa23 (query log ring buffer), 574e7ba, dfd6be2 and 9b7709a
  (device-new queue) on feature/dns-hot-path, 2026-11-27; measured
  afterwards on a single node with 1 core (512 MB and 1 GB) during the
  AdGuard Home comparison: 17,500–25,000 qps on the 70/20/10 mix with RSS
  at most 262 MB, no OOM kill (results on the perf host in
  /root/perf/results/adguard-compare/, not in the repo)
- [x] Stats — the hourly aggregator crashes the daemon under DNS load
  (`fatal error: concurrent map iteration and map write`, node-2 in the
  overload acceptance tests at 400–3,000 qps): `tryFlush` builds the top-N
  from the bucket's maps without the lock while `Observe` writes them;
  present since v0.1.0
  — fixed under `decisions/20261127-DirectFixAggregatorMapRace.md`
  — 2026-11-27
- [ ] Stats — demo note and UoR validation of the aggregator fix
- [ ] DNS — a node answers queries before its blocklists are loaded (after a
  rejoin or a restart), so blocked names resolve for a few seconds
- [x] Specs — DNS overload protection: functional spec validated by the
  UoR — 2026-11-27
- [x] DNS overload protection (v0.6.0): technical spec and the 8
  acceptance tests (`tests/acceptance/dns_overload_protection_test.go`,
  CI job `acceptance-overload`) validated by the UoR — 2026-11-27;
  `tools/dnsload` done; implementation merged to master (PR #6, 9104427)
- [x] DNS overload protection — default capacity measured on 2 cores /
  2 GB: 37,000 qps, set as `DefaultDNSCapacityQPS` and recorded in
  TS-DnsOverloadProtection § 9.1 — 2026-12-02
- [x] DNS overload protection — embedded SPA bundle rebuilt with the
  "DNS capacity (queries per second)" field — 2026-12-02
- [x] DNS overload protection — demo note
  `demos/dns-overload-protection/DEMO_NOTE.md` — 2026-12-02
- [x] DNS overload protection — v0.6.0 release notes and the "DNS
  capacity" section of `docs/src/configuration/dns.md` — 2026-12-02
- [x] DNS overload protection — demo note validated by the UoR —
  2026-12-03
- [ ] Release v0.6.0 — merge of `skoed-release-060` to master, tag
- [ ] API — `LeaderForward` (`apps/skoed/internal/api/middleware/forward.go:76`)
  reads the whole request body with no size limit on a follower, on
  routes outside the auth group (`/api/v1/auth/setup`,
  `/api/v1/cluster/join`, `/api/v1/cluster/mtls-bootstrap`): an
  unauthenticated client can make a follower buffer gigabytes, bounded
  only by the 30 s `ReadTimeout` (found in the review of
  `fix/audit-body-limit`, 2026-12-03)
- [ ] API — `PutBlockPageTemplate` cuts a template over 1 MiB silently
  (`io.LimitReader`, `handlers/blockpage.go:135`) instead of refusing it
- [ ] Stats — each flush within an hour (every 60 s) overwrites the stored
  hourly aggregate: `CmdStatsCommitHour` does a `Put` on (node,
  hourStart), so the stored hour holds only the last flush window's
  counts, not the whole hour (found while fixing the aggregator crash,
  2026-11-27); needs a UoR decision
- [ ] Specs — DNS startup readiness: decisions validated 2026-11-27,
  functional spec awaiting final UoR validation
- [ ] Raft — each `local-dns` write adds 45–56 KB to the Raft log and writes
  slow down as records accumulate (132 → 11 writes/s at 12,000 records)
- [ ] Blocklists — OISD in auto format loads 11 junk entries: `detectFormat`
  decides on the `[Adblock Plus]` header line, sees a space, picks hosts
- [ ] Blocklists — a deleted URL list's file stays on disk; after a restart
  `blocklistsync` logs `leader answered 404` for it
- [x] Packaging — after a container reboot skoed starts before the IP is
  set (`bind: cannot assign requested address`), restarted by systemd
  — fixed under `decisions/20261127-WaitForUnassignedListenAddress.md`
  — 2026-11-27
- [ ] Packaging — retroactive functional scenario with an `@fsid` owed by
  that exception: a node whose listen address is assigned after start
  waits for it
- [ ] Packaging — demo note and UoR validation of the wait for an
  unassigned listen address
- [ ] Tests — flaky under full-suite load: TestClientDohStatusEndpointShape,
  TestDotAppliesFilter (query log read right after the query),
  TestLeaseReplLeasesEndpointExposesSnapshot (login within 2 min)
- [ ] Tools — tools/traceability/traceability_check.sh only recognizes
  JS-style it(/test(; every Go acceptance test shows TODO_ONLY, so the
  check reports 0 OK and exits 1 (CI does not run it)
- [x] M50 — refactoring phase (3 commits up to 7f4150b), full suite again:
  599 pass, 1 known flake (passes 3/3 alone), `-race` clean — 2026-11-25
- [x] M50 — real-environment validation on a Proxmox 3-node cluster:
  `demos/m50/DEMO_NOTE.md` (0.3.2 → final rolling upgrade, compaction,
  iptables cut, failover pass; cross-host mTLS fails, pre-existing) — 2026-11-25
- [x] M50 — home cluster upgraded 0.3.2 → 0.5.0 from the .deb, skoed1
  (follower) then skoed2 (leader); backups in /root/skoed{1,2}-skoed-0.3.2-20261125.tgz
  on pve0/pve1. Blocking held throughout; shadow config.yaml 16 MB → 5.8 KB — 2026-11-25
- [ ] M50 — compact the home cluster's 1.8 GB `raft-log.bolt` once the log
  has truncated (needs ~64 new Raft entries; about one per hour on its own):
  check `GET /api/v1/cluster/status` → `raft.last_snapshot_index -
  raft.first_log_index <= 256` on both nodes, then one node at a time,
  follower first: `systemctl stop skoed`,
  `sudo -u skoed /var/lib/skoed/bin/skoed raft compact --data-dir /var/lib/skoed`,
  `systemctl start skoed`, wait until it has rejoined, delete
  `raft/raft-log.bolt.pre-compact`. Then lower the CTs back from 2 GB
- [x] Scripts — `scripts/proxmox-create.sh`, `proxmox-create-alpine.sh` and
  `proxmox-cluster.sh` default `SKOED_VERSION` to 0.6.0 (0.4.4 → 0.5.1
  → 0.5.2 → 0.5.3 → 0.6.0) — 2026-12-02
- [ ] Releases — an empty `v0.5.0` draft may be left over from the failed
  release run 40; delete it on GitHub if present
- [x] Release v0.5.1 — mTLS across hosts, DNS hot path, startup address
  wait (branch fix/boot-bind-retry) — tagged 2026-11-27 (c948813)
- [x] Release v0.5.2 — hotfix: stats aggregator crash (branch
  fix/aggregator-race) — tagged 2026-11-30 (331cbb2)
- [x] Packaging — a .deb upgrade leaves skoed disabled (`prerm.sh` runs
  `systemctl disable skoed` on upgrade too, `postinst.sh` never enables
  it), so the node stays stopped after the next reboot; present since
  v0.1.0, took the home cluster's DNS down from 2026-11-29 to 2026-12-01
  — fixed under
  `decisions/20261201-DirectFixPackageUpgradeDisablesService.md`
  — 2026-12-01
- [ ] Packaging — retroactive functional scenario with an `@fsid` owed by
  that exception: a node whose service is enabled and running before a
  .deb upgrade has it enabled and running after the upgrade and after a
  reboot (`specs/functional/native-packaging.feature`)
- [ ] Packaging — demo note and UoR validation of the package upgrade fix
- [x] Release v0.5.3 — hotfix: package upgrade disables the service
  (branch fix/package-enable) — tagged 2026-12-02 (da8a584)
- [ ] Ops — the live DNS outage of 2026-11-29 → 2026-12-01 went unnoticed
  for 2 days: add monitoring/alerting (e.g. the beszel instance on pve0)
  for DNS answers on 192.168.1.6/.7
- [ ] Tests — `tests/acceptance/run-in-docker.sh` still upgrades from
  `SKOED_PREVIOUS_REF=v0.4.4`; move it to the latest release (v0.5.1 or
  later) in a separate change
- [ ] Docs — the install pages use github.com/skoed/skoed while the scripts
  and README use ashmonger/skoed
- [x] M50 — demo note and UoR validation — 2026-11-25
- [x] DNS — `config.example.yaml` enables both `ipv4` and `ipv6`, and the
  daemon then fails with `listen tcp 0.0.0.0:53: bind: address already in
  use` (seen on Debian 13, also on master) — 2026-12-02, direct fix on
  `fix/default-config`
  (`decisions/20261202-DirectFixDualStackDnsBind.md`)
- [ ] Spec — retroactive scenario for the IPv4-only fallback when IPv6 is
  unavailable (`FS-DualStackDnsIPv4OnlyWhenIPv6Unavailable`), owed by
  `decisions/20261202-DirectFixDualStackDnsBind.md`
- [ ] Cluster — joining a node with mTLS fails when the leader is not the
  bootstrap node: `mtls-bootstrap status 500: {"error":"read CA key: open
  /var/lib/skoed/tls/cluster/ca.key: no such file or directory"}`; only
  the bootstrap node holds `ca.key` (seen 2026-12-02 on the perf cluster)

## Backlog

### Packaging + deployment (both shipped in M11 — strike)
- ~~Proxmox LXC script~~ — shipped in M11 (`scripts/proxmox-cluster.sh`)
- ~~Debian .deb packages~~ — shipped in M11 (goreleaser nfpm + `packaging/`)

### Strategic

- ~~**Find a better name.**~~ Done — name is **skoed**. — closed 2026-06-09

### Maybe

| Area | Feature |
|------|---------|
| DNS | Per-query upstream selection (route by domain pattern to different resolver) |
| DNS | DNSCrypt upstream support (outbound to upstream resolvers) |
| DNS | Automatic upstream discovery from DHCP / OS resolver (`/etc/resolv.conf`) |
| DNS | DoT/DoH upstream connection pooling (new TLS conn per query today) |
| DNS | DNS-over-QUIC (DoQ) upstream support |
| DNS | DNSSEC-aware caching (cache unchanged between modes today) |
| DNS | DNSSEC signing of local DNS entries (skoed is resolver-only) |
| DNS | Per-profile DNSSEC policy (cluster-wide mode only today) |
| DNS | Trust anchor auto-rollover (RFC 5011) |
| DNS | Full chain DNSSEC validation from embedded root KSK |
| DNS | Active-active cluster writes (any-node writes via Raft; leader serialises today) |
| DHCP | DHCPv6 full support |
| DHCP | DHCPv6 DUID as match criterion |
| DHCP | DHCP failover protocol awareness (ISC/Kea) |
| DHCP | Raft-replicated lease cache (node-local today) |
| DHCP | Lease persistence across leader restart (in-memory today) |
| DHCP | Bulk import of static assignments |
| DHCP | Per-client DHCP option overrides via UI (YAML-only today) |
| Security | Client-cert authentication on DoH/DoT endpoints |
| Security | Certificate pinning |
| Security | Certificate revocation lists (CRL / OCSP stapling) |
| Security | Per-node cert rotation without full cluster rotation |
| Security | Key rotation trigger via API (leader-automated today) |
| Security | Backup encryption key rotation after passphrase change |
| Security | Per-connection rate limiting |
| Security | Cosign signature verification of downloaded assets |
| Security | ACME DNS-01 challenge provider |
| Security | ACME / Let's Encrypt auto-renewal (manual certbot today) |
| Web UI | Drag-and-drop schedule editor |
| Web UI | Pause start / expiry notifications |
| Web UI | Dashboard alerts for new dynamic-client arrivals |
| Web UI | Cert status and rotation trigger UI (API-only today) |
| Web UI | DNSSEC mode toggle in UI (API-only today) |
| Web UI | Per-domain cache eviction via UI |
| Web UI | Lease list virtualization for large deployments |
| Cluster | Blue-green node replacement |
| Cluster | Canary-style partial rollouts |
| Cluster | Coordinated rolling cluster upgrade |
| Cluster | `node.advertise_address` separate from `node.api_address` |
| Cluster | Automated VIP health check integration in skoed API |
| Cluster | `SkoedNode` CRD per-pod status population |
| Cluster | Rolling binary upgrade safety validation (Kubernetes) |
| Cluster | Automated rollback on failed restart |
| API | Progress streaming over SSE during blocklist downloads |
| API | Upgrade progress via WebSocket / SSE (HTTP polling today) |
| API | Remote backup targets (S3, SFTP) — M31 deferred |
| API | Backup failure webhook event (`backup.failed`) — M31 deferred, use M22 |
| API | Retry-failure webhook / dead-letter queue for failed deliveries |
| API | Per-event webhook signing key rotation without endpoint delete |
| API | Binding overlap / conflict validation |
| API | Bulk-binding multiple (profile, blocklist) pairs in one request |
| API | `last_used_at` timestamp tracking per API token |
| Monitoring | High-cardinality per-domain / per-client Prometheus metrics |
| Monitoring | Push-mode Prometheus (Pushgateway) |
| Monitoring | Sub-hour granularity for cluster-wide stats |
| Security | HTTPS/TLS on block page redirect server — M33 deferred |
| Web UI | Rich media block pages (video, iframe) — M33 non-goal |
| Web UI | Per-domain block page granularity (per-profile today) — M33 non-goal |
| Web UI | Bypass button rate-limiting per profile — M33 non-goal |
| Monitoring | Streaming push of new aggregates (poll-only today) |
| Monitoring | Time-series histograms / percentile tracking |
| Monitoring | Per-domain granular audit trail for SafeSearch redirects |
| Packaging | Windows packaging |
| Packaging | Alpine Linux official `edge` repository |
| Packaging | Debian / Ubuntu official PPA |
| Packaging | AUR live push (CI step ready; needs `AUR_SSH_PRIVATE_KEY` secret) |
| Packaging | Firewall-rule generators (iptables / nftables / RouterOS / pfSense / UniFi) |
| Packaging | Curated DoH-resolver-IP database with auto-refresh |
| Packaging | "Closing the DoH gap" operator guide |
| Packaging | Release channel selection (stable / beta / nightly) |
| Extension | DNS filtering rule changes from the browser popup |
| Extension | Browser sync of extension settings across profiles |
| Extension | Mobile browser support |
| Extension | AMO / CWS store submission (manual install today) |

### Under reconsideration — needs UoR decision

- **Mobile application.** Deferred until there is confirmed evidence
  that "official" DNS (ISP resolver, DoH in browser/OS) is bypassed
  by skoed in the target deploy topology. Needs M7 API tokens first.
  — still open 2026-06-09

*(Transparent proxy, DPI/HTTP filtering, and cloud SaaS moved to permanent
non-goals — 2026-06-09)*

## Open questions

None for M2 design (see QUESTIONS_AND_ANSWERS.md for resolved M2 decisions).

## Resolved questions

- DNSSEC: transparent proxy — forward DNSSEC records (RRSIG, DNSKEY, DS, NSEC) as-is to clients that set the DO bit. skoed does not validate. — 2026-05-29
- Block policy: configurable per blocklist, with a global default. Supported values: NXDOMAIN, NULL (0.0.0.0 / ::), NODATA. — 2026-05-29
- IPv6: full dual-stack — DNS listener on IPv4 and IPv6, AAAA records in local DNS entries, IPv6 client identification in query log and profiles, NULL block returns both 0.0.0.0 and ::. — 2026-05-29
- Wildcard syntax: `*.example.com` matches the apex (`example.com`) and all subdomains at any depth (`sub.example.com`, `a.b.example.com`). Applies to both blocklists and allowlists. — 2026-05-29
- Client groups (M3): a client may belong to multiple groups; effective rules are the union of all group blocklists and all group allowlists. Ungrouped clients use a built-in default group. — 2026-05-29
- Client identification (M3): primary = DHCP API integration (Kea REST API, dnsmasq lease file, ISC DHCP lease file, generic HTTP API); fallback = IP-only identification when no DHCP integration is configured or IP is not in the lease table. — 2026-05-29

## Hypotheses

- H1: `miekg/dns` is sufficient for skoed's DNS engine needs (forwarding + root resolution). — **VALIDATED** at M1 implementation (2026-05-29).
- H2: Quorum-based primary step-down (last-seen + health checks) prevents split-brain in practice for home/lab scale (≤ 10 nodes). — **OBSOLETED 2026-05-29** by H4 (Raft architecture).
- H3: SSE over HTTP/1.1 is sufficient for config sync transport. — **OBSOLETED 2026-05-29** by H4 (Raft architecture).
- H4: hashicorp/raft + go.etcd.io/bbolt are operationally suitable for skoed's workload (≤10 nodes, ≤1 write/day per cluster, ~1–10 MB state). — open, validate throughout M2.

## Done when

- Milestone 1: single node serves DNS, blocks ads, serves local entries, supports config import/export. All acceptance tests green. — **DONE** 2026-05-29.
- Milestone 2: primary + 2 replicas brought up in `docker compose`; config change on primary visible on replicas within 10s; manual + opt-in auto failover work; cluster status dashboard surfaces node roles and last-seen.
