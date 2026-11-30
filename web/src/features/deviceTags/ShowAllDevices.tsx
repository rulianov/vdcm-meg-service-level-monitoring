import { Button } from '@/components/ui/Button'
import { useTagActions } from './useTagFilter'

/** "Show all devices": the way out of an empty or narrowed view. */
export function ShowAllDevices({ className }: { className?: string }) {
  const { clear } = useTagActions()
  return (
    <Button onClick={clear} {...(className && { className })}>
      Show all devices
    </Button>
  )
}
