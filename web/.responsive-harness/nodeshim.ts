// Browser stand-ins for the three node: modules src/test/pathFixtures.ts imports (it reads golden files only for the MEG case, unused here).
export const readFileSync = (): never => { throw new Error('no fs in the harness') }
export const dirname = (p: string) => p
export const resolve = (...p: string[]) => p.join('/')
export const fileURLToPath = (u: string) => u
