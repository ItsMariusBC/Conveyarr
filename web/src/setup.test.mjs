import assert from 'node:assert/strict'
import test from 'node:test'
import { importersOf, isReady, resumeAt } from './setup.ts'

const key = { id: 'torbox', full: false }
const app = (kind, connected) => ({ id: kind, kind, name: kind, category: kind, connected })
const state = (debrids, ...apps) => ({ debrids, apps })

test('a new account starts with the service', () => {
  assert.equal(isReady(state([])), false)
  assert.equal(resumeAt(state([])), 'debrideur')
})

test('a refused key comes back to the service, another one goes on', () => {
  assert.equal(resumeAt(state([{ ...key, account: { ok: false } }])), 'debrideur')
  for (const account of [undefined, { ok: true }]) assert.equal(resumeAt(state([{ ...key, account }])), 'applications')
  assert.equal(resumeAt(state([{ ...key, account: { ok: false } }, { id: 'debridlink', full: false, account: { ok: true } }])), 'applications')
})

test('an application counts once connected, and only if it imports', () => {
  assert.equal(isReady(state([key], app('radarr', false))), false)
  assert.equal(isReady(state([key], app('prowlarr', true))), false)
  assert.equal(isReady(state([], app('radarr', true))), false)
  assert.equal(isReady(state([key], app('prowlarr', true), app('sonarr', true))), true)
  assert.deepEqual(importersOf(state([key], app('prowlarr', true), app('radarr', false), app('sonarr', true))).map((a) => a.id), ['sonarr'])
})
