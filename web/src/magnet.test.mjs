import assert from 'node:assert/strict'
import test from 'node:test'
import { handlerURL, isMagnetPage, magnetIn } from './magnet.ts'

const hash = 'c12fe1c06bba254a9dc9f519b335aa7c1367a88a'
const magnet = `magnet:?xt=urn:btih:${hash}&dn=Un+film%20%26%20sa+suite&tr=udp%3A%2F%2Ftracker.example%3A1337%2Fannounce`
/** What the browser does with the address it was given. */
const open = (link) => new URL(handlerURL('https://home.example/conveyarr/#/partage').replace('%s', encodeURIComponent(link))).hash

test('the address keeps the prefix of a proxy and never sends the link to the server', () => {
  assert.equal(handlerURL('https://home.example/conveyarr/#/partage'), 'https://home.example/conveyarr/#/ajouter?magnet=%s')
  assert.equal(new URL(handlerURL('http://localhost:8585/')).search, '')
})

test('a magnet arrives unchanged', () => {
  assert.equal(magnetIn(open(magnet)), magnet)
  assert.equal(magnetIn(open(`MAGNET:?dn=x&xt=urn:btih:${hash.toUpperCase()}`)), `magnet:?dn=x&xt=urn:btih:${hash.toUpperCase()}`)
  for (const xt of ['urn:btih:YEX6DQDLXISUVHOJ6UM3GNNKPQJWPKEK', `urn:btmh:1220${hash}${hash.slice(0, 24)}`]) {
    assert.equal(magnetIn(open(`magnet:?xt=${xt}`)), `magnet:?xt=${xt}`)
  }
  assert.equal(magnetIn(open(`magnet:?xt.1=urn:btih:${hash}`)), `magnet:?xt.1=urn:btih:${hash}`)
})

test('anything else is refused', () => {
  for (const link of [
    '', 'magnet:', 'magnet:?dn=film', 'magnet:?xt=urn:btih:abc', `magnet:?xt=urn:ed2k:${hash}`, hash,
    `https://site.example/a.torrent?xt=urn:btih:${hash}`, `javascript:alert(1)//?xt=urn:btih:${hash}`, 'http://192.168.1.1/',
  ]) assert.equal(magnetIn(open(link)), undefined, link)
  for (const page of ['', '#/transferts', '#/ajouter', '#/ajouter?lien=' + encodeURIComponent(magnet), '#/recherche?magnet=' + encodeURIComponent(magnet)]) {
    assert.equal(magnetIn(page), undefined, page)
  }
})

test('a magnet cannot bring a second link: each line of the dialog is one', () => {
  for (const line of ['\n', '\r\n', '\t\n']) {
    assert.equal(magnetIn(open(`magnet:?xt=urn:btih:${hash}${line}http://192.168.1.1/a.torrent`)), undefined)
    assert.doesNotMatch(magnetIn(open(`${magnet}${line}http://192.168.1.1/a.torrent`)), /\s/)
  }
})

test('only the address made for the links is theirs', () => {
  assert.equal(isMagnetPage(open(magnet)), true)
  assert.equal(isMagnetPage(open('http://site.example')), true)
  for (const page of ['', '#/transferts', '#/ajouter-un-truc']) assert.equal(isMagnetPage(page), false)
})
