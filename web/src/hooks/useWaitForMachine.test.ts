import { describe, expect, it } from 'vitest';
import type { PersonalHost } from '../api/types';
import { detectOnlineMachine } from './useWaitForMachine';

function makeHost(overrides: Partial<PersonalHost>): PersonalHost {
  return {
    host_id: 'host_1',
    hostname: 'dev-box',
    os: 'linux',
    arch: 'amd64',
    agent_version: '1.1.0',
    channel: 'stable',
    first_seen: 1000,
    last_heartbeat: 2000,
    last_event_at: 2000,
    online_status: 'online',
    clock_offset: 0,
    clock_skew_warning: false,
    rejected_count: 0,
    corrected_count: 0,
    update_status: 'ok',
    parse_errors: {},
    pending: 0,
    backfilling: false,
    ...overrides,
  };
}

describe('detectOnlineMachine', () => {
  it('detects a newly registered host immediately', () => {
    const baseline = new Map<string, number>([['host_1', 2000]]);
    const nextHosts = [
      makeHost({ host_id: 'host_1', hostname: 'old-box', last_heartbeat: 2000 }),
      makeHost({ host_id: 'host_2', hostname: 'new-laptop', last_heartbeat: 3000 }),
    ];

    expect(detectOnlineMachine(baseline, nextHosts)).toEqual({
      host_id: 'host_2',
      hostname: 'new-laptop',
      isNew: true,
    });
  });

  it('detects an existing host when its heartbeat advances', () => {
    const baseline = new Map<string, number>([['host_1', 2000]]);
    const nextHosts = [makeHost({ host_id: 'host_1', hostname: 'dev-box', last_heartbeat: 5000 })];

    expect(detectOnlineMachine(baseline, nextHosts)).toEqual({
      host_id: 'host_1',
      hostname: 'dev-box',
      isNew: false,
    });
  });

  it('returns null when nothing changed since baseline', () => {
    const baseline = new Map<string, number>([['host_1', 2000]]);
    const nextHosts = [makeHost({ host_id: 'host_1', hostname: 'dev-box', last_heartbeat: 2000 })];

    expect(detectOnlineMachine(baseline, nextHosts)).toBeNull();
  });
});
