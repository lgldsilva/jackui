/// <reference types="vite/client" />
import { expect, it } from 'vitest'

// PlayerProvider.private.test.tsx watches what leaves the browser on the paths it takes.
// This is the other half: whatever the player's code can call to change something on the
// server has to be in this list, so that a new writer is not added without deciding what
// it does during a private playback (see usePrivatePlayback).
const WRITERS = {
  'asks whether the playback is private': [
    'castStart', 'downloadCreate', 'favoriteAdd', 'libraryUpdateResume', 'streamAdd', 'streamInfo', 'streamMetadata',
  ],
  'only at the click of the user': [
    'castCommand', 'castStop', 'favoriteRemoveBatch', 'favoriteSetFolderBatch', 'folderCreate', 'localCacheStart',
  ],
  'sends the video name and possibly dialogue only during public playback': ['checkSubtitle'],
  'says nothing about what the user watched': [
    'fetchMediaToken', 'resolveArt', 'streamMetadataBatch', 'streamPrefetch', 'streamViewerClose', 'streamViewerOpen',
    'usePlaybackIntent.ts',
  ],
}

const api = import.meta.glob<string>('../../api/*.ts', { query: '?raw', import: 'default', eager: true })
const sources = import.meta.glob<string>(['./*.ts', './*.tsx', '../PlayerModal.tsx', '../PlayerProvider.tsx', '!./*.test.*'], { query: '?raw', import: 'default', eager: true })

/** The api functions that send something other than a GET, straight or through another. */
function writers() {
  const code = Object.entries(api).filter(([file]) => !file.includes('.test.')).flatMap(([, source]) =>
    source.split(/^(?=export )/m).flatMap(part => {
      const name = /^export (?:async )?(?:const|function) (\w+)/.exec(part)?.[1]
      return name ? [{ name, part }] : []
    }))
  const found = new Set(['localPlay']) // a GET that records the file in the library
  for (let before = -1; before !== found.size;) {
    before = found.size
    for (const { name, part } of code) {
      if (/\bapi\s*\.(post|put|patch|delete)\b/.test(part) || [...found].some(f => new RegExp(`\\b${f}\\(`).test(part))) found.add(name)
    }
  }
  return found
}

it('every writer of the player is judged', () => {
  const known = writers()
  const used = new Set(Object.entries(sources).flatMap(([file, source]) => {
    const code = source.replace(/^\s*\/\/.*$/gm, '')
    const direct = /\bapi\s*\.(post|put|patch|delete)\b/.test(code) ? [file.split('/').pop()!] : []
    return [...direct, ...[...known].filter(name => new RegExp(`\\b${name}\\(`).test(code))]
  }))
  expect([...used].sort()).toEqual(Object.values(WRITERS).flat().sort())
})
