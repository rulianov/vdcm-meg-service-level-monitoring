import { Wrench } from 'lucide-react'
import type { ReactNode } from 'react'
import type { HealthIconName } from '@/domain/health'
import type { SeverityIconName } from '@/domain/severity'

/*
 * State and severity glyphs. Shapes differ on purpose so a state is never
 * identified by colour alone (docs/UI_DESIGN.md §1.5). Filled shapes use
 * currentColor; the knocked-out symbol uses the --on-state token.
 */

interface GlyphProps {
  name: string
  children: ReactNode
  className?: string
}

function Glyph({ name, children, className }: GlyphProps) {
  return (
    <svg
      viewBox="0 0 16 16"
      className={className ?? 'size-4 shrink-0'}
      data-icon={name}
      aria-hidden="true"
      focusable="false"
    >
      {children}
    </svg>
  )
}

const OCTAGON = '5,1 11,1 15,5 15,11 11,15 5,15 1,11 1,5'
const knock = {
  stroke: 'var(--on-state)',
  strokeWidth: 1.8,
  strokeLinecap: 'round' as const,
  strokeLinejoin: 'round' as const,
  fill: 'none',
}

export function HealthIcon({ name, className }: { name: HealthIconName; className?: string }) {
  switch (name) {
    case 'octagon-x':
      return (
        <Glyph name={name} className={className}>
          <polygon points={OCTAGON} fill="currentColor" />
          <path d="M5.5 5.5l5 5M10.5 5.5l-5 5" {...knock} />
        </Glyph>
      )
    case 'triangle-alert':
      return (
        <Glyph name={name} className={className}>
          <path d="M8 1.5L15 14H1z" fill="currentColor" stroke="currentColor" strokeWidth={1.2} strokeLinejoin="round" />
          <path d="M8 6v3.6" {...knock} />
          <circle cx="8" cy="11.9" r="1" fill="var(--on-state)" />
        </Glyph>
      )
    case 'circle-check':
      return (
        <Glyph name={name} className={className}>
          <circle cx="8" cy="8" r="7" fill="currentColor" />
          <path d="M4.8 8.2l2.2 2.2 4.2-4.6" {...knock} />
        </Glyph>
      )
    case 'circle-help':
      return (
        <Glyph name={name} className={className}>
          <circle cx="8" cy="8" r="6.4" fill="none" stroke="currentColor" strokeWidth={1.5} />
          <path
            d="M6.3 6.3a1.8 1.8 0 1 1 2.7 1.6c-.7.4-1 .8-1 1.5"
            fill="none"
            stroke="currentColor"
            strokeWidth={1.5}
            strokeLinecap="round"
          />
          <circle cx="8" cy="11.6" r="0.9" fill="currentColor" />
        </Glyph>
      )
    case 'wrench':
      return (
        <Wrench
          className={className ?? 'size-4 shrink-0'}
          data-icon={name}
          aria-hidden="true"
          strokeWidth={2.2}
        />
      )
  }
}

export function SeverityIcon({ name, className }: { name: SeverityIconName; className?: string }) {
  switch (name) {
    case 'octagon':
      return (
        <Glyph name={name} className={className}>
          <polygon points={OCTAGON} fill="currentColor" />
        </Glyph>
      )
    case 'triangle':
      return (
        <Glyph name={name} className={className}>
          <path d="M8 1.5L15 14H1z" fill="currentColor" stroke="currentColor" strokeWidth={1.2} strokeLinejoin="round" />
        </Glyph>
      )
    case 'diamond':
      return (
        <Glyph name={name} className={className}>
          <polygon points="8,1 15,8 8,15 1,8" fill="currentColor" />
        </Glyph>
      )
    case 'circle-alert':
      return (
        <Glyph name={name} className={className}>
          <circle cx="8" cy="8" r="7" fill="currentColor" />
          <path d="M8 4.4v4.2" {...knock} />
          <circle cx="8" cy="11.3" r="1" fill="var(--on-state)" />
        </Glyph>
      )
    case 'circle-info':
      return (
        <Glyph name={name} className={className}>
          <circle cx="8" cy="8" r="7" fill="currentColor" />
          <circle cx="8" cy="4.9" r="1" fill="var(--on-state)" />
          <path d="M8 7.3v4.4" {...knock} />
        </Glyph>
      )
  }
}
