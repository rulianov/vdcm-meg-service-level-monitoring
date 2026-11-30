import type { ServicePath } from '@/api/path'
import type { NetEndpoint } from '@/domain/netEndpoint'
import { singleHop } from './flowFixtures'

/*
 * Network endpoints (docs/DESIGN_STREAM_ENDPOINTS.md) in the shape and the words the server sends (internal/netendpoint: `text` is the short form with its
 * arrow, `detail` the sentence). The values are the ones of the lab captures: the RIST output with internal port :26000 and network port 34004, the SRT caller to
 * 203.0.113.12:5000, the SRT caller input from 192.0.2.16:34001. A rendezvous and a dual-streaming output exist in no capture; they are written after the grammar.
 */
export const EP = {
  srtListenerOut: {
    mode: 'listener',
    port: 34003,
    text: ':34003',
    detail: 'SRT listener: waits for callers on UDP port 34003, on all addresses of the device.',
  },
  srtListenerIn: {
    mode: 'listener',
    port: 7900,
    text: ':7900',
    detail: 'SRT listener: waits for the sender on UDP port 7900, on all addresses of the device.',
  },
  srtCallerOut: {
    mode: 'caller',
    port: 5000,
    host: '203.0.113.12',
    text: '→ 203.0.113.12:5000',
    detail: 'SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port.',
  },
  srtCallerIn: {
    mode: 'caller',
    port: 34001,
    host: '192.0.2.16',
    text: '← 192.0.2.16:34001',
    detail: 'SRT caller: pulls from 192.0.2.16, UDP port 34001.',
  },
  ristListenerOut: {
    mode: 'listener',
    port: 34004,
    profile: 'Main',
    text: ':34004',
    detail: 'RIST listener: waits for callers on UDP port 34004, on all addresses of the device.',
  },
  ristListenerBound: {
    mode: 'listener',
    port: 34004,
    bind: '192.0.2.101',
    iface: 'Data2',
    profile: 'Simple',
    text: '192.0.2.101:34004',
    detail: 'RIST listener: waits for callers on UDP port 34004, on 192.0.2.101 (Data2). Also uses UDP port 34005 for RTCP.',
  },
  srtRendezvous: {
    mode: 'rendezvous',
    port: 34010,
    host: 'studio-b.example.net',
    text: '↔ studio-b.example.net:34010',
    detail: 'SRT rendezvous with studio-b.example.net, UDP port 34010: both ends use the same port.',
  },
  /** Dual streaming: a main and a backup caller; `text` is the joined short form, as the server writes it. */
  srtTwoLegs: {
    mode: 'caller',
    port: 5000,
    host: '203.0.113.12',
    text: '→ 203.0.113.12:5000 + → 203.0.113.13:5000',
    detail: 'SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port. Backup stream: SRT caller: sends to 203.0.113.13, UDP port 5000. The device chooses its own local port.',
    backup: {
      mode: 'caller',
      port: 5000,
      host: '203.0.113.13',
      text: '→ 203.0.113.13:5000',
      detail: 'SRT caller: sends to 203.0.113.13, UDP port 5000. The device chooses its own local port.',
    },
  },
} satisfies Record<string, NetEndpoint>

const LANE = 'lane:proc:tc'

/** xCoder 03: an SRT caller input, a transcode, a RIST listener output with a bit rate, an SRT caller output and a UDP output. `net: false` is the same path from an older server. */
export function xcoderPath(net = true): ServicePath {
  const ep = <T,>(e: T) => (net ? { endpoint: e } : {})
  return singleHop(
    {
      vdcm: { id: 'v-3', name: 'xCoder 03' },
      inputs: [{ id: 'in', label: 'IN SRT caller :25005', protocol: 'SRT', ...ep(EP.srtCallerIn) }],
      blocks: [{ id: 'tc', type: 'transcode', label: 'Transcode', detail: { family: 'transcode', name: 'ULTRA Champions League' } }],
      outputs: [
        { id: 'o-rist', label: 'OUT RIST listener :26000', protocol: 'RIST', origin: 'processed', bitrate: 6_000_000, ...ep(EP.ristListenerOut) },
        { id: 'o-srt', label: 'OUT SRT caller :26001', protocol: 'SRT', origin: 'processed', ...ep(EP.srtCallerOut) },
        { id: 'o-udp', label: 'OUT 233.31.1.10:50000', protocol: 'UDP', origin: 'processed' },
      ],
      edges: [['in', 'tc', LANE], ['tc', 'o-rist', LANE], ['tc', 'o-srt', LANE], ['tc', 'o-udp', LANE]],
      lanes: [{ id: LANE, kind: 'processed', label: 'Transcode · ULTRA', summary: '3 outputs', inputs: ['in'], blocks: ['tc'], outputs: ['o-rist', 'o-srt', 'o-udp'], packagers: [] }],
    },
    's1',
  )
}
