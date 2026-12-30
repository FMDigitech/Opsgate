-- Pre-1.0 improvements: SSH key passphrase, unified alert channel presets & event subscriptions, Proxmox SSH host-key pinning.

ALTER TABLE credentials ADD COLUMN IF NOT EXISTS passphrase TEXT NOT NULL DEFAULT '';

ALTER TABLE alert_channels DROP CONSTRAINT IF EXISTS alert_channels_kind_check;
ALTER TABLE alert_channels ADD CONSTRAINT alert_channels_kind_check
    CHECK (kind IN ('webhook', 'email', 'slack', 'discord', 'telegram', 'ntfy'));
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS events TEXT[] NOT NULL DEFAULT ARRAY['alert'];

ALTER TABLE pve_servers ADD COLUMN IF NOT EXISTS ssh_host_key TEXT NOT NULL DEFAULT '';
