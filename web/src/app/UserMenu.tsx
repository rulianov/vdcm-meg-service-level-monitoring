import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { ChevronDown, LogOut, User } from 'lucide-react'
import { DENSITIES, type Density } from '@/preferences/preferences'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { Session } from '@/api/session'

const DENSITY_LABEL: Record<Density, string> = {
  compact: 'Compact',
  comfortable: 'Comfortable',
  wall: 'Wall',
}

const item =
  'flex cursor-pointer items-center gap-2 rounded-chip px-2 py-1.5 outline-none data-[highlighted]:bg-surface'

export function UserMenu({ session, onSignOut }: { session: Session; onSignOut: () => void }) {
  const { preferences, update } = usePreferences()
  const name = session.user.displayName ?? session.user.username

  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger
        aria-label={`User menu for ${name}`}
        className="flex items-center gap-1.5 rounded-chip border border-line bg-surface px-2 py-1 hover:bg-raised"
      >
        <User className="size-4" aria-hidden="true" />
        <span className="max-w-32 truncate">{name}</span>
        <ChevronDown className="size-3.5" aria-hidden="true" />
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align="end"
          sideOffset={6}
          className="z-50 min-w-56 rounded-card border border-line bg-raised p-1 text-fg shadow-raised"
        >
          <DropdownMenu.Label className="px-2 py-1.5">
            <span className="block font-semibold">{name}</span>
            <span className="text-fg-2">Role: {session.role}</span>
          </DropdownMenu.Label>
          <DropdownMenu.Separator className="my-1 h-px bg-line" />
          <DropdownMenu.Label className="section-label px-2 py-1">Density</DropdownMenu.Label>
          <DropdownMenu.RadioGroup
            value={preferences.density}
            onValueChange={(value) => {
              const density = DENSITIES.find((d) => d === value)
              if (density) update({ density })
            }}
          >
            {DENSITIES.map((d) => (
              <DropdownMenu.RadioItem key={d} value={d} className={item}>
                <span className="inline-flex size-3 items-center justify-center rounded-full border border-fg-2">
                  <DropdownMenu.ItemIndicator>
                    <span className="block size-1.5 rounded-full bg-accent" />
                  </DropdownMenu.ItemIndicator>
                </span>
                {DENSITY_LABEL[d]}
              </DropdownMenu.RadioItem>
            ))}
          </DropdownMenu.RadioGroup>
          <DropdownMenu.Separator className="my-1 h-px bg-line" />
          <DropdownMenu.Item className={item} onSelect={onSignOut}>
            <LogOut className="size-4" aria-hidden="true" />
            Sign out
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
