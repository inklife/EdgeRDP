export type User = {
  id: number;
  username: string;
  must_change_password: boolean;
  created_at: string;
};

export type Device = {
  id: number;
  name: string;
  subdomain: string;
  host: string;
  port: number;
  tunnel_port: number;
  enabled: boolean;
  online: boolean;
  last_heartbeat: string | null;
  agent_version?: string | null;
  created_at: string;
};

export type Page<T> = {
  items: T[];
  total: number;
  page: number;
  page_size: number;
};

export type DevicePage = Page<Device> & {
  counts: {
    total: number;
    online: number;
    enabled: number;
    disabled: number;
  };
};

export type ConnectionSession = {
  id: number;
  device_id?: number | null;
  device_name?: string | null;
  subdomain: string;
  sni: string;
  client_ip: string;
  client_port: number;
  backend_address: string;
  started_at: string;
  ended_at: string | null;
  duration_ms?: number | null;
  status: string;
  failure_stage: string;
  failure_reason: string;
  bytes_client_to_backend: number;
  bytes_backend_to_client: number;
  created_at: string;
};

export type AuditLog = {
  id: number;
  event_type: string;
  result: string;
  actor_user_id?: number | null;
  username: string;
  ip_address: string;
  target_type: string;
  target_id?: number | null;
  message: string;
  metadata: string;
  created_at: string;
};

export type PublicConfig = {
  server_domain?: string;
  web_url?: string;
  admin_https_url?: string;
  admin_http_url?: string;
  tunnel_address?: string;
  tunnel_port?: number;
  rdp_port?: number;
  rdp_address_format?: string;
  https_enabled?: boolean;
  https_provider?: string;
  http_fallback_port?: number;
  update_url?: string;
};

export type Status = {
  total_devices: number;
  online_devices: number;
  enabled_devices: number;
  total_sessions: number;
  failed_sessions: number;
  server_domain: string;
  web_url: string;
  tunnel_address: string;
  rdp_port: number;
};

export type UpdateManifest = {
  version: string;
  channel: string;
  platform: string;
  url: string;
  sha256: string;
  size: number;
  notes?: string;
  signature?: string;
  published_at: string;
};

export type UpdateInfo = {
  configured: boolean;
  channel: string;
  platform: string;
  url: string;
  next_version?: string;
  signature_mode?: string;
  version_source?: "manifest-next-patch" | "manifest-fallback" | "manual" | string;
  signature_source?: string;
  manifest?: UpdateManifest;
};
