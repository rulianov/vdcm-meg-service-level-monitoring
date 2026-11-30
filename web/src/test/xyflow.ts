/*
 * React Flow in jsdom: the environment has no DOMMatrix, and measures nothing. The nodes of the path
 * diagram carry their own width and height, so a transform parser and a resize observer are enough.
 * Import this file first in a test that renders the path diagram.
 */
class DOMMatrixReadOnlyStub {
  m22 = 1
  constructor(transform?: string) {
    const scale = transform?.match(/scale\(([\d.]+)\)/)?.[1]
    if (scale !== undefined) this.m22 = Number(scale)
  }
}
Object.defineProperty(globalThis, 'DOMMatrixReadOnly', { configurable: true, value: DOMMatrixReadOnlyStub })
Object.defineProperty(window, 'DOMMatrixReadOnly', { configurable: true, value: DOMMatrixReadOnlyStub })
