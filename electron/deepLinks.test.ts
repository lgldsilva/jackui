import { test } from 'node:test'
import assert from 'node:assert/strict'
import { DeepLinkInbox, magnetFromArgv, toMagnet } from './deepLinks.js'

const MAGNET = 'magnet:?xt=urn:btih:' + 'a'.repeat(40)

test('only magnet: and jackui: links are forwarded', () => {
  assert.equal(toMagnet(MAGNET), MAGNET)
  assert.equal(toMagnet('jackui://?xt=urn:btih:abc'), 'magnet:?xt=urn:btih:abc')
  assert.equal(toMagnet('jackui:///?xt=urn:btih:abc'), 'magnet:?xt=urn:btih:abc')
  assert.equal(toMagnet('https://example.com/'), null)
})

test('finds the link among the command-line arguments', () => {
  assert.equal(magnetFromArgv(['/opt/JackUI/jackui', '--dev', MAGNET]), MAGNET)
  assert.equal(magnetFromArgv(['/opt/JackUI/jackui']), null)
})

// Regression: a link that launched the app was sent to a window that did not
// exist yet and was lost.
test('holds links until a page listens, then delivers in order', () => {
  const sent: string[] = []
  const inbox = new DeepLinkInbox((m) => sent.push(m))
  inbox.deliver('one')
  inbox.deliver('two')
  assert.deepEqual(sent, [])
  inbox.listening()
  assert.deepEqual(sent, ['one', 'two'])
  inbox.deliver('three')
  assert.deepEqual(sent, ['one', 'two', 'three'])
  inbox.pageLeft()
  inbox.deliver('four')
  assert.equal(sent.length, 3)
  inbox.listening()
  assert.deepEqual(sent, ['one', 'two', 'three', 'four'])
})

test('bounds what it holds', () => {
  const sent: string[] = []
  const inbox = new DeepLinkInbox((m) => sent.push(m))
  for (let i = 0; i < 200; i++) inbox.deliver(String(i))
  inbox.listening()
  assert.equal(sent.length, 50)
})
