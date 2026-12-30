// Client dell'API: stessa origine, sessione nel cookie HttpOnly (nessun token in JS).

export type Role = "admin" | "operator" | "readonly";

// Same keys as users.Sections in the backend, which is what enforces them.
export const SECTIONS = {
  hosts: "Hosts",
  monitoring: "Monitoring",
  containers: "Docker containers",
  kubernetes: "Kubernetes",
  proxmox: "Proxmox",
  backups: "Backups",
  audit: "Audit log",
  ai: "AI Assistant",
  credentials: "Credentials",
};
export type Section = keyof typeof SECTIONS;
// Limits given by the directory groups: null = everything, [] = nothing.
export type Access = { folder_ids: number[] | null; sections: Section[] | null };
export const can = (user: User, section: Section) =>
  user.role === "admin" || !user.sections || user.sections.includes(section);

export type User = Partial<Access> & {
  id: number;
  email: string;
  role: Role;
  active: boolean;
  created_at: string;
  realm_id: number | null; // null = local account
  must_change_password?: boolean;
};
export type AuditEntry = {
  id: number;
  at: string;
  actor: string;
  action: string;
  target?: string;
  ip?: string;
  outcome: "ok" | "denied" | "error" | "pending";
  detail?: Record<string, unknown>;
};
export type Credential = {
  id: number;
  name: string;
  kind: "ssh_key" | "password";
  username?: string;
  has_passphrase?: boolean;
  host_count?: number;
  created_at: string;
};

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

export async function api<T>(
  path: string,
  init?: { method?: string; body?: unknown },
): Promise<T> {
  const res = await fetch(`/api${path}`, {
    method: init?.method ?? "GET",
    credentials: "same-origin",
    headers: init?.body ? { "Content-Type": "application/json" } : undefined,
    body: init?.body ? JSON.stringify(init.body) : undefined,
  });
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => null);
  if (!res.ok)
    throw new ApiError(
      res.status,
      data?.error ?? `Request failed (${res.status})`,
    );
  return data as T;
}

export type Folder = { id: number; name: string; parent_id: number | null };
export type Group = { id: number; name: string };
export type Tag = { id: number; name: string; color: string };
export type Profile = "trusted" | "restricted";
export type Host = {
  id: number;
  name: string;
  address: string;
  port: number;
  username: string;
  credential_id: number;
  credential_name: string;
  folder_id: number | null;
  group_id: number | null;
  group_name: string | null;
  profile: Profile;
  host_key: string | null;
  tags: Tag[];
  created_at: string;
};
export type ExecResult = {
  host_id: number;
  host_name: string;
  status: "ok" | "failed" | "denied" | "error" | "pending_approval";
  approval_id?: number;
  exit_code: number | null;
  stdout: string;
  stderr: string;
  truncated: boolean;
  error?: string;
  duration_ms: number;
};
export type TokenLevel = "read" | "exec" | "privileged";
export type ApiToken = {
  id: number;
  name: string;
  level: TokenLevel;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
};
export type Approval = {
  id: number;
  pve_id?: number;
  created_at: string;
  user_email: string;
  via: string;
  host_name: string;
  command: string;
  class: string;
  status: "pending" | "running" | "executed" | "denied" | "expired";
  decided_by: string | null;
  result?: ExecResult;
};
export type Run = ExecResult & {
  id: number;
  command: string;
  user_email?: string;
  started_at: string;
};

export type FileEntry = {
  name: string;
  path: string;
  size: number;
  is_dir: boolean;
  is_link: boolean;
  mode: string;
  modified: string;
};
export type AiSettings = {
  configured: boolean;
  provider?: string;
  base_url?: string;
  model?: string;
  key_set: boolean;
};
export type ChatStep = {
  tool: string;
  error: boolean;
  pending: boolean;
  summary: string;
};
export type ChatSession = { id: number; title: string; updated_at: string };
export type ChatMessage = {
  role: "user" | "assistant";
  content: string;
  steps?: ChatStep[];
};

export type DockerContainer = {
  network: string;
  disk: string;
  pids: string;
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  ports: string;
  stack: string;
  cpu: string;
  memory: string;
};
export type HostDocker = {
  host_id: number;
  host_name: string;
  profile: Profile;
  error?: string;
  agent: boolean;
  containers: DockerContainer[];
  images: { name: string; id: string; size: string }[];
  volumes: { name: string; driver: string }[];
};
export type PveServer = {
  id: number;
  name: string;
  url: string;
  fingerprint: string;
  can_operate: boolean;
  created_at: string;
};
export type PveGuest = {
  kind: "qemu" | "lxc";
  vmid: number;
  name: string;
  node: string;
  status: string;
  template: boolean;
  cpu: number;
  maxcpu: number;
  mem: number;
  maxmem: number;
  disk: number;
  maxdisk: number;
  uptime: number;
};
export type PveStorage = {
  name: string;
  node: string;
  status: string;
  type: string;
  shared: boolean;
  content: string[];
  disk: number;
  maxdisk: number;
};
export type PveMedia = {
  media: {
    storage: string;
    node: string;
    name: string;
    volid: string;
    kind: "iso" | "vztmpl" | "backup";
    format: string;
    size: number;
    vmid?: number; // backups: the guest that was saved
    ctime?: number; // backups: unix seconds
  }[];
  truncated?: boolean;
};
// A network a card can be attached to: a bridge of one node, or an SDN network (node is empty, it exists everywhere).
export type PveBridge = {
  node: string;
  name: string;
  type: "bridge" | "OVSBridge" | "vnet";
  vlan_aware: boolean;
  active: boolean;
  cidr?: string;
  comment?: string;
};
export type PveNIC = {
  key: string; // net0, net1...
  model?: string; // VM only
  mac?: string;
  bridge: string;
  vlan: number;
  firewall: boolean;
  ip?: string;
};
// The settings the edit form shows as "now".
export type PveGuestConfig = {
  cores: number;
  sockets?: number;
  memory_mb: number;
  swap_mb?: number;
  cpu_type?: string;
  machine?: string;
  viommu?: string;
  bios?: string;
  ostype?: string;
  onboot: boolean;
  agent: boolean;
  tags?: string;
  description?: string;
  vga?: string;
  cpu_limit?: number;
  cpu_units?: number;
  numa?: boolean;
  balloon_mb?: number;
  cpu_flags?: string[];
  cpu_hidden?: boolean;
  hv_vendor_id?: string;
  protection?: boolean;
  nameserver?: string;
  searchdomain?: string;
  vcpus?: number;
  hotplug?: string;
  tablet: boolean;
  startup_order?: number;
  startup_up?: number;
  startup_down?: number;
  timezone?: string;
  tty?: number;
  cmode?: string;
  disks: PveDisk[];
  nics: PveNIC[];
};
// A VM disk/CD-ROM or a container volume (rootfs, mp0...), as Proxmox stores it.
export type PveDisk = { key: string; volume: string; size?: string; cdrom?: boolean; path?: string; no_backup?: boolean };
// The answer to a create request sent with ?preview=1: what would go to Proxmox, nothing is queued.
export type PveCreatePreview = {
  status: "preview";
  message: string;
  config: [string, string][];
};
export type PvePoint = {
  t: number;
  cpu: number;
  mem: number;
  maxmem: number;
  netin: number;
  netout: number;
  diskread: number;
  diskwrite: number;
};
export type PveOverview = {
  nodes: {
    name: string;
    status: string;
    cpu: number;
    maxcpu: number;
    mem: number;
    maxmem: number;
    uptime: number;
  }[];
  guests: PveGuest[];
  storage: PveStorage[];
  pools?: string[];
  truncated?: boolean;
};
// One entry of the all-clusters view: the overview, or the reason the server did not answer.
export type PveCluster = {
  id: number;
  name: string;
  can_operate: boolean;
  overview?: PveOverview;
  error?: string;
};
export type K8sCluster = {
  managed: boolean;
  id: number;
  name: string;
  server: string;
  created_at: string;
};
export type K8sOverview = {
  nodes: {
    name: string;
    ready: boolean;
    roles: string[];
    version: string;
    cpu: string;
    memory: string;
  }[];
  namespaces: { name: string; phase: string }[];
  pods: {
    uid: string;
    owner: string;
    containers: {
      name: string;
      image: string;
      running: boolean;
      restarts: number;
    }[];
    namespace: string;
    name: string;
    phase: string;
    ready: string;
    restarts: number;
    node: string;
    created: string;
  }[];
  truncated: boolean;
};

// Directory sign-in (Active Directory / LDAP)
export type RealmMapping = Access & { group_dn: string; role: Role };
export type Realm = {
  id: number;
  name: string;
  url: string;
  fingerprint: string;
  base_dn: string;
  bind_dn: string;
  user_filter: string;
  nested: boolean;
  enabled: boolean;
  created_at: string;
  mappings: RealmMapping[];
  users: number;
};
export type RealmDetection = { kind: "ad" | "ldap"; url: string; fingerprint: string; domain: string; base_dns: string[] };
export type RealmGroup = { dn: string; name: string };
export type RealmLookup = Access & { dn: string; login: string; groups: string[]; role: Role | ""; mapped: boolean };

// Backups & automated restore verification (M6)
export type BackupTargetKind = "local" | "sftp" | "s3";
export type BackupSourceKind = "postgres" | "mysql" | "docker_volume" | "directory";

export type BackupTarget = {
  id: number;
  name: string;
  kind: BackupTargetKind;
  config: Record<string, unknown>;
  secret_set: boolean;
  created_at: string;
};

export type BackupJob = {
  id: number;
  name: string;
  enabled: boolean;
  host_id: number;
  host_name: string;
  source_kind: BackupSourceKind;
  source_config: Record<string, unknown>;
  source_secret_set: boolean;
  target_id: number;
  target_name: string;
  target_kind: BackupTargetKind;
  schedule: string;
  retention_count: number;
  encrypt: boolean;
  verify_enabled: boolean;
  verify_host_id: number | null;
  verify_host_name?: string;
  verify_schedule: string;
  verify_config: Record<string, unknown>;
  last_backup_at: string | null;
  last_backup_status: string;
  last_verify_at: string | null;
  last_verify_status: string;
  created_at: string;
};

export type BackupRun = {
  id: number;
  job_id: number;
  job_name: string;
  source_kind: BackupSourceKind;
  target_name: string;
  trigger: string;
  triggered_by: string;
  status: "running" | "ok" | "failed" | "pruned";
  started_at: string;
  finished_at: string | null;
  duration_ms: number;
  artifact_key: string;
  size_bytes: number;
  sha256: string;
  encrypted: boolean;
  error?: string;
  last_verify_status: string;
  last_verified_at: string | null;
};

export type BackupVerification = {
  id: number;
  job_id: number;
  job_name: string;
  run_id: number;
  verify_host_id: number | null;
  verify_host_name: string;
  trigger: string;
  triggered_by: string;
  status: "running" | "verified" | "failed";
  started_at: string;
  finished_at: string | null;
  duration_ms: number;
  checksum_ok: boolean;
  restore_ok: boolean;
  check_ok: boolean;
  summary: string;
  report: string;
  error?: string;
};

// Monitoring & Alerts (M7)
export type MonitorKind = "agent" | "snmp" | "node_exporter";
export type ServiceState = "pending" | "ok" | "warn" | "crit" | "unknown";

export type MonitorService = {
  target_id: number;
  target_name: string;
  key: string;
  kind: string;
  name: string;
  phase: "new" | "monitored" | "disabled"; // what a person decided
  vanished: boolean; // decided on, but no longer found
  monitored: boolean; // phase is monitored and no rule disables it
  override: boolean;
  warn: number | null;
  crit: number | null;
  disabled_rule: number | null;
  level_rule: number | null;
  state: ServiceState;
  value: number | null;
  summary: string;
  changed_at: string;
};

export type MonitorThreshold = { kind: string; warn: number | null; crit: number | null; attempts: number };
export type MonitorServiceRule = {
  id: number;
  action: "disable" | "levels";
  kind: string;
  item: string;
  host: string;
  warn: number | null;
  crit: number | null;
};
export type CheckKind = "http" | "tcp";
export type ChannelKind = "webhook" | "email" | "slack" | "discord" | "telegram" | "ntfy";
export type AlertSeverity = "info" | "warning" | "critical";
export type AlertMetric =
  | "cpu_pct"
  | "mem_pct"
  | "disk_pct"
  | "load1"
  | "net_rx_bps"
  | "net_tx_bps"
  | "target_down"
  | "service_down";

export type FilesystemMetric = {
  mount: string;
  used_bytes: number;
  total_bytes: number;
  pct: number;
};

export type SystemdUnit = {
  name: string;
  load: string;
  active: string;
  sub: string;
  description?: string;
};

export type ListeningPort = {
  proto: string;
  address: string;
  port: number;
  process?: string;
};

export type MonitorSnapshot = {
  collected_at: string;
  reachable: boolean;
  sys_name?: string;
  sys_descr?: string;
  cpu_pct?: number;
  mem_pct?: number;
  mem_used_bytes?: number;
  mem_total_bytes?: number;
  disk_pct?: number;
  disk_used_bytes?: number;
  disk_total_bytes?: number;
  load1?: number;
  net_rx_bps?: number;
  net_tx_bps?: number;
  uptime_sec?: number;
  modules?: string[];
  agent_version?: string;
  filesystems?: FilesystemMetric[];
  systemd_units?: SystemdUnit[];
  listening_ports?: ListeningPort[];
};

export type MonitorTarget = {
  id: number;
  name: string;
  kind: MonitorKind;
  enabled: boolean;
  host_id: number | null;
  host_name?: string;
  address: string;
  port: number;
  config: Record<string, unknown>;
  secret_set: boolean;
  interval_sec: number;
  last_collected_at: string | null;
  last_status: string;
  last_error?: string;
  last_snapshot?: MonitorSnapshot;
  services?: Partial<Record<ServiceState, number>>; // monitored services by state
  discovery?: { new: number; vanished: number }; // services to review
  agent_update?: boolean; // asked for and not done yet
  agent_update_error?: string;
  created_at: string;
};

export type MonitorDatabase = {
  id: number;
  name: string;
  engine: "postgres" | "mysql";
  host: string;
  port: number;
  username: string;
  password_set: boolean;
  dbname: string;
  tls: boolean;
};

export type MetricSample = {
  id: number;
  target_id: number;
  collected_at: string;
  reachable: boolean;
  cpu_pct?: number;
  mem_pct?: number;
  mem_used_bytes?: number;
  mem_total_bytes?: number;
  disk_pct?: number;
  disk_used_bytes?: number;
  disk_total_bytes?: number;
  load1?: number;
  net_rx_bps?: number;
  net_tx_bps?: number;
  uptime_sec?: number;
};

export type ServiceCheck = {
  id: number;
  name: string;
  kind: CheckKind;
  enabled: boolean;
  host_id: number | null;
  host_name?: string;
  target_id: number | null;
  target_name?: string;
  config: Record<string, unknown>;
  interval_sec: number;
  last_checked_at: string | null;
  last_status: string;
  last_latency_ms: number;
  last_message?: string;
  created_at: string;
};

export type AlertChannel = {
  id: number;
  name: string;
  kind: ChannelKind;
  enabled: boolean;
  events?: string[];
  config: Record<string, unknown>;
  secret_set: boolean;
  created_at: string;
};

export type AlertRule = {
  id: number;
  name: string;
  enabled: boolean;
  target_id: number | null;
  target_name?: string;
  check_id: number | null;
  check_name?: string;
  metric: AlertMetric;
  operator: "gt" | "gte" | "lt" | "lte" | "eq";
  threshold: number;
  consecutive: number;
  cooldown_sec: number;
  severity: AlertSeverity;
  channel_ids: number[];
  state: "ok" | "firing";
  firing: { target_id: number | null; check_id: number | null; name: string; since: string }[];
  last_fired_at: string | null;
  last_resolved_at: string | null;
  created_at: string;
};

export type DeliveryResult = {
  channel_id: number;
  channel_name: string;
  kind: string;
  ok: boolean;
  error?: string;
};

export type AlertEvent = {
  id: number;
  rule_id: number | null;
  rule_name: string;
  target_id: number | null;
  target_name?: string;
  check_id: number | null;
  check_name?: string;
  metric: string;
  severity: AlertSeverity;
  status: "firing" | "resolved";
  value?: number;
  threshold?: number;
  message: string;
  deliveries: DeliveryResult[];
  created_at: string;
};

export type MonitoringOverview = {
  summary: {
    targets_total: number;
    targets_ok: number;
    targets_error: number;
    checks_total: number;
    checks_up: number;
    checks_down: number;
    rules_total: number;
    alerts_firing: number;
  };
  targets: MonitorTarget[];
  checks: ServiceCheck[];
  rules: AlertRule[];
  recent_events: AlertEvent[];
};

// One machine of the map in the Overview; items = its containers, guests or pods.
export type FleetNode = {
  kind: "host" | "proxmox" | "kubernetes";
  id: number; // 0 = known to the monitoring only
  target_id?: number;
  name: string;
  state: "ok" | "warn" | "crit" | "unknown";
  detail?: string;
  items: { ok: number; warn: number; crit: number; off: number };
};

export type DashboardSummary = {
  version: string;
  hosts: {
    total: number;
    trusted: number;
    restricted: number;
    no_credential: number;
  };
  approvals: {
    pending_count: number;
    pending: Approval[];
  };
  monitoring: {
    targets_total: number;
    targets_ok: number;
    targets_error: number;
    checks_total: number;
    checks_up: number;
    checks_down: number;
    alerts_firing: number;
    firing_rules: AlertRule[];
    problems?: MonitorService[];
  };
  backups: {
    jobs_total: number;
    last_ok: number;
    last_failed: number;
    verified_ok: number;
    verified_failed: number;
  };
  proxmox_servers: number;
  k8s_clusters: number;
  recent_audit: AuditEntry[];
};
