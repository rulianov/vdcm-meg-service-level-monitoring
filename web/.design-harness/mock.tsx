import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import { CASES } from './cases'
import { buildScene } from './scene'
import { DesignA } from './designA'
import { DesignB } from './designB'
import { DesignC } from './designC'
import { HaPair, LoopThrough, SplicePill } from './extras'

const q = new URLSearchParams(window.location.search)
document.documentElement.setAttribute('data-theme', q.get('theme') ?? 'dark')
const design = q.get('design') ?? 'A'
const c = (CASES[q.get('case') ?? 'goldplaza'] ?? (CASES.goldplaza as () => never))()
const scene = buildScene(c.path, c.rel)
const sheets: Record<string, [string, string][]> = {
  '1': [['REDUNDANCY LOST: the standby has no signal, the main is untouched', 'goldplaza_lost'], ['BOTH LOST: no healthy leg', 'bothlost'], ['Revertive on its backup: a WARNING, it should return', 'samename_backup'], ['Idle standby, activation Auto: normal, not a loss', 'idle']],
  '2': [['Program switching: alternate on air (INFO, never a warning), with a virtual alternate', 'alternates'], ['Hitless merge with one leg lost', 'merge_lost'], ['Mixed: on the fallback leg (only that leg warns)', 'many_fallback']],
}

const mount = document.getElementById('root') as HTMLElement
createRoot(mount).render(
  <div className="p-3" id="canvas" style={q.get('zoom') ? { transform: `scale(${q.get('zoom') ?? '1'})`, transformOrigin: 'top left', width: 'max-content' } : { width: 'max-content' }}>
    {design === 'A' && <DesignA scene={scene} />}
    {design === 'B' && <DesignB scene={scene} />}
    {design === 'C' && <DesignC scene={scene} />}
    {design === 'sheet' && (
      <div className="flex flex-col gap-6">
        {(sheets[q.get('set') ?? '1'] ?? []).map(([t, id]) => {
          const cc = (CASES[id] as () => typeof c)()
          return (
            <section key={id}>
              <h2 className="mb-2 text-body font-semibold">{t}</h2>
              <DesignC scene={buildScene(cc.path, cc.rel)} />
            </section>
          )
        })}
        {q.get('set') === '2' && (
          <div className="flex flex-col gap-4"><HaPair /><LoopThrough /><SplicePill /></div>
        )}
      </div>
    )}
  </div>,
)
const measure = () => { document.body.setAttribute('data-canvas-h', String(Math.ceil((document.getElementById('canvas')?.getBoundingClientRect().height ?? 0)))) }
setTimeout(measure, 800)
setTimeout(measure, 2000)
