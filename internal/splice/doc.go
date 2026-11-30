// Owner: WP12 (wave-0b stub by WP9, docs/REDUNDANCY_DELTAS.md 2.10 and section 3).
//
// Package splice is the splice and program-switching monitor: the discovery loop splice_discover, the poll loop
// splice_poll, the splice_channel store (migration 00030) and Load(ctx, q, serviceEntityIDs), which the redundancy
// engine and the path read. It is not a redundancy group. A splice is a timed substitution (Primary to Insertion and
// back) on a service, not a failover: nothing in this package raises an alarm, changes a health or marks a service as
// running on a backup. An active insertion is information only.
//
// Nothing runs and nothing is sent to a device until RedundancyModel.SpliceMonitor is true: Loops.Enabled is nil
// (disabled) by default, and the loops it builds return before any I/O while it reports false.
//
// # Load per device
//
// Discovery reads GET /OutputServices/{id}/Processing once per live output service per DiscoverEvery (1 h), two
// requests at a time, through the shared client limiter. A device with n output services costs n/3600 requests per
// second (12 services: 0.003/s, 0.2 requests per minute). If the first few services are all refused (403, 404, 410) the
// round stops after notOfferedAbort requests and is retried in an hour.
//
// The poll reads GET /OutputServices/{id}/Processing/DpiStatus only for channels whose DPI mode is on, at most
// DefaultPerTick (20) per PollInterval (30 s), in turn. A device with c such channels costs min(c, 20)/30 requests per
// second: 0 for a device without DPI (the lab), 0.03/s for one channel, never more than 0.67/s (40 per minute). A
// service whose DpiStatus is refused (403, 404, 409, 410) is not polled again for NotOfferedFor (1 h).
//
// # What the other packages call
//
//   - Load / LoadForServices read the stored state (path live merge, redundancy "during splice", service detail).
//   - DuringSplice / Splicing say whether a service is in a splice (insertion now, or changed within RecentChange).
//   - Loops.Factory returns the two collector loops of a device; the wiring sets Reader, Q and Enabled.
package splice
