import { useId } from 'react'
import type { Light } from '../FlowWires'
import type { FlowHop, Trace } from '../flowModel'
import type { RowModel } from '../model'
import type { Scene } from '../redundancyScene'
import { COMPACT_ZOOM } from '../routing'
import type { RedGeometry } from './geometry'
import type { BodyCtx } from './parts'
import { RedundancyLanes } from './RedundancyLanes'

/*
 * The card of a hop with redundancy groups (docs/DESIGN_REDUNDANCY_VIEW.md, design C "signal lanes", chosen by the owner on 2026-11-12). It is
 * placed by the path layout like any card (its size and the ports of its blocks come from `redGeometry`), so the links between devices meet
 * its blocks; the device upstream of the main is drawn inside it when the scene absorbed it. A hop the scene cannot draw stays a classic card.
 */

export interface RedundancyCardProps {
  hop: FlowHop
  scene: Scene
  geo: RedGeometry
  x: number
  y: number
  w: number
  selectedId: string | undefined
  selectedLinkId: string | undefined
  lit: Trace | undefined
  onSelect: (row: RowModel) => void
  onSelectLink: (id: string) => void
  onLight: Light
  /** The zoom of the flow: below `COMPACT_ZOOM` the Make active buttons leave the tiles (as in the classic card). */
  scale: number
}

export function RedundancyCard({ hop, scene, geo, x, y, w, selectedId, selectedLinkId, lit, onSelect, onSelectLink, onLight, scale }: RedundancyCardProps) {
  const uid = useId().replaceAll(':', '')
  const ctx: BodyCtx = { hop, selectedId, selectedLinkId, lit, onSelect, onSelectLink, onLight, uid, compact: scale < COMPACT_ZOOM }
  return (
    <section
      data-hop={hop.key}
      data-active={hop.active}
      data-redundancy-card
      role="group"
      aria-label={hop.vdcmName}
      style={{ left: x, top: y, width: Math.max(w, geo.w), height: geo.h }}
      // The frame is transparent and the card is over the links between devices: they run behind the tiles and the text of the card and end at
      // the tile they feed.
      className="absolute z-[2]"
    >
      <RedundancyLanes scene={scene} geo={geo} ctx={ctx} />
    </section>
  )
}
