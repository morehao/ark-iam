import { describe, expect, it } from 'vitest'
import { defaultScope, resolveScope } from './config'

describe('resolveScope', () => {
  it('prefers explicit scope over runtime, env and default', () => {
    expect(resolveScope('openid rag.read', 'openid runtime', 'openid env')).toBe('openid rag.read')
  })

  it('falls back to runtime, env then default', () => {
    expect(resolveScope(undefined, 'openid runtime', 'openid env')).toBe('openid runtime')
    expect(resolveScope(undefined, undefined, 'openid env')).toBe('openid env')
    expect(resolveScope()).toBe(defaultScope)
  })

  it('normalizes whitespace and ignores blank candidates', () => {
    expect(resolveScope('  openid   rag.read \n rag.write ', 'openid runtime')).toBe('openid rag.read rag.write')
    expect(resolveScope('   ', '')).toBe(defaultScope)
  })
})
