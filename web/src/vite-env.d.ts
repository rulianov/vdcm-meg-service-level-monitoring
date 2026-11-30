/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Set to "true" to include the /dev/components catalogue in a production build. */
  readonly VITE_ENABLE_CATALOGUE?: string
}

interface ImportMeta {
  readonly env: ImportMetaEnv
}
