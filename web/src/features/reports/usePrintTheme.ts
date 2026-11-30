import { useEffect, useState } from 'react'
import { flushSync } from 'react-dom'

/**
 * True while the browser prepares a print (the Print button or Ctrl+P). The report switches to the
 * light theme for that time, so a PDF is readable on paper whatever theme the screen uses.
 * `flushSync` makes the change land before the print preview takes its snapshot.
 */
export function usePrintTheme(): boolean {
  const [printing, setPrinting] = useState(false)
  useEffect(() => {
    const before = () => {
      flushSync(() => {
        setPrinting(true)
      })
    }
    const after = () => {
      setPrinting(false)
    }
    window.addEventListener('beforeprint', before)
    window.addEventListener('afterprint', after)
    return () => {
      window.removeEventListener('beforeprint', before)
      window.removeEventListener('afterprint', after)
    }
  }, [])
  return printing
}
