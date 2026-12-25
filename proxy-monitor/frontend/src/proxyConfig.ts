import type { Config, ProxyConfig, ProxyStatus } from './types';

export function normalizeProxy(proxy: ProxyConfig): ProxyConfig {
  const name = proxy.name.trim();
  const host = proxy.host.trim();
  const port = Number(proxy.port);
  if (!name || !host || !Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error('Name, host and a port from 1 to 65535 are required.');
  }
  return {
    ...proxy, name, host, port, tcp_check: proxy.tcp_check ?? true, udp_check: proxy.udp_check ?? false,
    tags: [...new Set((proxy.tags ?? []).map(tag => tag.trim()).filter(Boolean))],
  };
}

export function updateProxyConfig(config: Config, id: string, changes: Partial<ProxyConfig>) {
  const index = config.proxies.findIndex(proxy => `${proxy.host}:${proxy.port}` === id);
  if (index < 0) throw new Error('This proxy no longer exists. Close this window and refresh the dashboard.');
  const current = config.proxies[index]!;
  const proxy = normalizeProxy({ ...current, name: current.name || current.host, ...changes });
  if (config.proxies.some((item, i) => i !== index && item.host.trim() === proxy.host && item.port === proxy.port)) {
    throw new Error('A proxy with this host and port already exists.');
  }
  return { proxy, config: { ...config, proxies: config.proxies.map((item, i) => i === index ? proxy : item) } };
}

export function applyProxyConfig(current: ProxyStatus, config: ProxyConfig): ProxyStatus {
  const id = `${config.host}:${config.port}`;
  const moved = current.id !== id;
  const disabled = !config.tcp_check && !config.udp_check;
  return {
    ...current, id, name: config.name, host: config.host, port: config.port, tags: config.tags,
    tcp_check: config.tcp_check, udp_check: config.udp_check,
    status: disabled ? 'disabled' : moved || current.status === 'disabled' ? 'unknown' : current.status,
    is_alive: !disabled && !moved && current.is_alive, checking: !disabled && !moved && current.checking,
    ...(moved ? { stats: {}, external_ip: null, last_checked: null, fresh_until: null } : {}),
  };
}
