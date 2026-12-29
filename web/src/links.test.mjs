import assert from 'node:assert/strict'
import test from 'node:test'
import { linksIn, matchHosts } from './links.ts'

test('pasting several links keeps the invalid lines for correction', () => {
  const links = linksIn('  bad\r\n https://files.example/a?token=hidden\n\nhttps://indexer.example/b.NZB?q=1\nmagnet:?xt=abc\nhttp://site.example/c.torrent')
  assert.deepEqual(links.map((l) => l.kind), ['invalid', 'web', 'nzb', 'torrent', 'torrent'])
  assert.equal(links[1].text, 'https://files.example/a?token=hidden')
  assert.equal(links[1].domain, 'files.example')
  for (const bad of ['ftp://files.example/a', 'https://', 'https://files.example/a b', 'javascript:alert(1)']) assert.equal(linksIn(bad)[0].kind, 'invalid')
})

test('domains match on DNS boundaries and distinguish a quota from an outage', () => {
  const hosts = { torbox: { 'file.example': 'online', 'rg.to': 'quota' }, debridlink: { 'file.example': 'offline', '1fichier.com': 'online' } }
  assert.deepEqual(matchHosts(hosts, 'cdn.file.example').providers, ['torbox'])
  assert.equal(matchHosts(hosts, 'badfile.example').providers.length, 0)
  assert.equal(matchHosts(hosts, 'file.example.evil').providers.length, 0)
  assert.match(matchHosts(hosts, 'rg.to').reason, /quota/i)
  assert.match(matchHosts(hosts, 'file.example', 'debridlink').reason, /indisponible/i)
})

test('only unknown domains fall back to torrent downloads', () => {
  const hosts = { torbox: { 'file.example': 'online', 'rg.to': 'quota' }, debridlink: { 'down.example': 'offline' } }
  const result = matchHosts(hosts, 'tracker.example')
  assert.equal(result.torrent, true)
  assert.match(result.reason, /\.torrent/)
  assert.ok(!matchHosts(hosts, 'file.example', 'debridlink').torrent)
  assert.ok(!matchHosts(hosts, 'down.example').torrent)
  assert.ok(!matchHosts(hosts, 'rg.to').torrent)
  const missing = matchHosts({ ...hosts, torbox: null }, 'tracker.example')
  assert.ok(!missing.torrent)
  assert.match(missing.reason, /indisponible/)
})
