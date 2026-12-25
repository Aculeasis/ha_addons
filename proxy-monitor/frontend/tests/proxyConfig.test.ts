import assert from 'node:assert/strict';
import { test } from 'node:test';
import { applyProxyConfig, normalizeProxy, updateProxyConfig } from '../src/proxyConfig.ts';
import type { Config, ProxyConfig, ProxyStatus } from '../src/types.ts';

const first: ProxyConfig = { name: 'First', host: 'first', port: 1080, username: 'user', password: 'secret', tags: ['home'], tcp_check: true, udp_check: true };
const second: ProxyConfig = { ...first, name: 'Second', host: 'second' };
const config = { server: { port: 8099 }, monitoring: {}, storage: {}, proxies: [first, second] } as Config;

test('quick toggles preserve credentials, other proxies, order and global settings', () => {
  const result = updateProxyConfig(config, 'first:1080', { tcp_check: false, udp_check: false });
  assert.equal(result.proxy.password, 'secret');
  assert.equal(result.proxy.username, 'user');
  assert.deepEqual(result.proxy.tags, ['home']);
  assert.equal(result.proxy.tcp_check, false);
  assert.equal(result.proxy.udp_check, false);
  assert.equal(result.config.proxies[1], second);
  assert.equal(result.config.server, config.server);
  assert.equal(result.config.monitoring, config.monitoring);
  assert.equal(result.config.storage, config.storage);
  assert.equal(config.proxies[0]!.tcp_check, true);
});

test('edits trim fields and tags, reject duplicate addresses and missing proxies', () => {
  const result = updateProxyConfig(config, 'first:1080', { name: ' New ', host: ' new ', port: 1081, tags: [' a ', 'a', ''] });
  assert.equal(result.proxy.name, 'New');
  assert.equal(result.proxy.host, 'new');
  assert.deepEqual(result.proxy.tags, ['a']);
  assert.throws(() => updateProxyConfig(config, 'first:1080', { host: 'second' }), /already exists/);
  assert.throws(() => updateProxyConfig(config, 'missing:1080', {}), /no longer exists/);
  for (const changes of [{ name: ' ' }, { host: '' }, { port: 0 }, { port: 65536 }, { port: 1.5 }, { port: NaN }]) {
    assert.throws(() => normalizeProxy({ ...first, ...changes }), /required/);
  }
});

test('disabled proxies retain history and can be enabled again without exposing credentials', () => {
  const current = applyProxyConfig({ id: 'first:1080', status: 'alive', is_alive: true, checking: true,
    stats: { total: { tcp: { total: 5, success: 5, fail: 0 } } } } as ProxyStatus, first);
  const disabled = applyProxyConfig(current, { ...first, tcp_check: false, udp_check: false });
  assert.equal(disabled.status, 'disabled');
  assert.equal(disabled.checking, false);
  assert.equal(disabled.is_alive, false);
  assert.equal(disabled.stats, current.stats);
  assert.equal('password' in disabled, false);
  assert.equal('username' in disabled, false);
  const enabled = applyProxyConfig(disabled, first);
  assert.equal(enabled.status, 'unknown');
  const clean = applyProxyConfig({ id: 'first:1080', status: 'disabled', stats: {} } as ProxyStatus, first);
  assert.equal('password' in clean, false);
  assert.equal('username' in clean, false);
});

test('quick edits keep the default checks for legacy proxy configurations', () => {
  const legacy = { proxies: [{ host: 'legacy', port: 1080 }] } as Config;
  const { proxy } = updateProxyConfig(legacy, 'legacy:1080', { udp_check: true });
  assert.equal(proxy.name, 'legacy');
  assert.equal(proxy.tcp_check, true);
  assert.equal(proxy.udp_check, true);
  assert.deepEqual(proxy.tags, []);
});

test('changing the address resets old results and follows the new proxy ID', () => {
  const current = { id: 'first:1080', status: 'alive', stats: { total: { tcp: { total: 1 } } }, last_checked: 123, fresh_until: 456, external_ip: '192.0.2.1' } as ProxyStatus;
  const moved = applyProxyConfig(current, { ...first, host: 'new', port: 1081 });
  assert.equal(moved.id, 'new:1081');
  assert.equal(moved.status, 'unknown');
  assert.deepEqual(moved.stats, {});
  assert.equal(moved.last_checked, null);
  assert.equal(moved.fresh_until, null);
  assert.equal(moved.external_ip, null);
});
