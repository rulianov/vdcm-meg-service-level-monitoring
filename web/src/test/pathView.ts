import { DEFAULT_PREFERENCES, storageKey, type PathView } from '@/preferences/preferences'

/**
 * Chooses how the Path tab draws a service for the user of the fake backend ("alice"): the flow of functional blocks
 * is the default, the table of device cards is the other view. Call it before the app is rendered; the test setup
 * clears the storage after every test.
 */
export function preferPathView(view: PathView, user = 'alice'): void {
  localStorage.setItem(storageKey(user), JSON.stringify({ ...DEFAULT_PREFERENCES, pathView: view }))
}
