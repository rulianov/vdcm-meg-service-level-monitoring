import { useQuery } from '@tanstack/react-query'
import { vdcmInterfacesQuery, type BondView, type InterfaceView } from '@/api/vdcmHealth'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { formatBitRate, formatRate, formatSpeed } from './format'
import { cell, NoData, numCell, PlainTable, StateWord, Updated } from './parts'

function StateOf({ i }: { i: InterfaceView }) {
  return i.state === 'up' ? (
    <StateWord tone="ok" label="up" />
  ) : i.state === 'down' ? (
    <StateWord tone="alarm" label="down" title="The kernel reports the interface down (no carrier or switched off)" />
  ) : (
    <StateWord tone="unknown" label={i.state} />
  )
}

/** Bond membership: the bond a member belongs to, the members of a bond, or nothing. */
function Membership({ i, bond }: { i: InterfaceView; bond: BondView | undefined }) {
  if (i.role === 'master') {
    return (
      <>
        <span className="font-medium">bond</span>
        {bond && (
          <span className="ml-1 text-fg-2">
            {bond.activeMembers} of {bond.configuredMembers} active{bond.members && bond.members.length > 0 ? `: ${bond.members.join(' + ')}` : ''}
          </span>
        )}
      </>
    )
  }
  if (i.role === 'member') return <>member{i.bond ? ` of ${i.bond}` : ''}</>
  return <span className="text-fg-muted">–</span>
}

/** Interfaces tab (UI_DESIGN §4.5): state, speed, rates, errors and drops, and bond membership. */
export function InterfacesTab({ vdcmId }: { vdcmId: string }) {
  const query = useQuery(vdcmInterfacesQuery(vdcmId))
  const { preferences } = usePreferences()
  const now = useNow(15_000)

  if (query.isPending) return <SkeletonRows rows={5} label="Loading the interfaces" />
  if (query.isError && !query.data) return <QueryError what="the interfaces" error={query.error} onRetry={() => void query.refetch()} />
  const data = query.data
  if (data.observedAt === null || data.interfaces.length === 0) {
    return (
      <NoData
        title="No interface data yet"
        description="The monitor has not read the host metrics (:9103) of this device yet. Interfaces appear after the first scrape."
      />
    )
  }
  const bonds = new Map(data.bonds.map((b) => [b.name, b]))
  const degraded = data.bonds.filter((b) => b.degraded)

  return (
    <div className="flex flex-col gap-3">
      <Updated iso={data.observedAt} now={now} zone={preferences.timeZone} stale={data.stale} />
      {query.isError && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">Could not refresh. Showing the data loaded earlier.</p>
      )}
      {degraded.map((b) => (
        <p key={b.name} role="status" className="rounded-chip border border-state-warning px-2 py-1.5" data-bond-degraded={b.name}>
          Bond {b.name} runs on {b.activeMembers} of {b.configuredMembers} members: the redundancy of its link is lost
          {b.membersDown && b.membersDown.length > 0 ? ` (down: ${b.membersDown.join(', ')})` : ''}.
        </p>
      ))}
      <PlainTable
        caption="Network interfaces of the device host"
        headers={[
          { label: 'Interface' },
          { label: 'State' },
          { label: 'Bond' },
          { label: 'Speed', align: 'right' },
          { label: 'Rx', align: 'right' },
          { label: 'Tx', align: 'right' },
          { label: 'Drops', align: 'right' },
          { label: 'Errors', align: 'right' },
          { label: 'Carrier changes', align: 'right' },
        ]}
      >
        {data.interfaces.map((i) => {
          const up = i.state === 'up'
          const drops = i.rxDrops + i.txDrops
          const errors = i.rxErrors + i.txErrors
          const dropRate = i.rxDropsPerS !== undefined && i.txDropsPerS !== undefined ? i.rxDropsPerS + i.txDropsPerS : undefined
          const errorRate = i.rxErrorsPerS !== undefined && i.txErrorsPerS !== undefined ? i.rxErrorsPerS + i.txErrorsPerS : undefined
          return (
            <tr key={i.name} data-state={i.state} className="border-b border-line last:border-b-0">
              <th scope="row" className={`${cell} font-medium whitespace-nowrap`}>
                {i.name}
                {i.kind === 'virtual' && <span className="ml-1.5 rounded-chip border border-line px-1 text-data font-normal text-fg-2">virtual</span>}
              </th>
              <td className={cell}><StateOf i={i} /></td>
              <td className={cell}><Membership i={i} bond={bonds.get(i.name)} /></td>
              <td className={numCell}>{up ? formatSpeed(i.speedMbps) : '–'}</td>
              <td className={numCell}>{up ? formatBitRate(i.rxBps) : '–'}</td>
              <td className={numCell}>{up ? formatBitRate(i.txBps) : '–'}</td>
              <td className={numCell} title={`${String(drops)} since boot (rx ${String(i.rxDrops)}, tx ${String(i.txDrops)})${dropRate !== undefined ? `, now ${formatRate(dropRate, '/s')}` : ''}`}>
                {up ? drops : '–'}
              </td>
              <td className={numCell} title={`${String(errors)} since boot (rx ${String(i.rxErrors)}, tx ${String(i.txErrors)})${errorRate !== undefined ? `, now ${formatRate(errorRate, '/s')}` : ''}`}>
                {up ? errors : '–'}
              </td>
              <td className={numCell}>{i.carrierChanges}</td>
            </tr>
          )
        })}
      </PlainTable>
      <p className="text-data text-fg-2">
        Rates are measured between two scrapes (30 s). Drops, errors and carrier changes count since the host booted. Which bond a member
        belongs to is read from the interface flags and is only shown when the host has a single bond.
      </p>
    </div>
  )
}
