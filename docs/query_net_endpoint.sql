-- Read-only. SRT/RIST/Zixi entities: how many carry attrs.netEndpoint, per device, kind, protocol.
SELECT v.name AS device, e.kind, e.protocol, e.removed_at IS NOT NULL AS removed,
       count(*) AS entities,
       count(*) FILTER (WHERE e.attrs ? 'netEndpoint') AS with_endpoint,
       min(e.name) FILTER (WHERE NOT (e.attrs ? 'netEndpoint')) AS example_without,
       min(e.attrs->>'mode') FILTER (WHERE NOT (e.attrs ? 'netEndpoint')) AS mode_without,
       min(e.attrs->>'receptionPort') FILTER (WHERE NOT (e.attrs ? 'netEndpoint')) AS port_without
  FROM entity e JOIN vdcm v ON v.id = e.vdcm_id
 WHERE e.protocol IN ('SRT','RIST','ZIXI') AND e.kind IN ('source','output_ts','output_ltts')
 GROUP BY 1,2,3,4 ORDER BY 1,2,3;
