export const demo = false

const path = '/api/sessions'

async function readBoard() {
  const response = await fetch(path, {signal: AbortSignal.timeout(10000)})
  if (!response.ok) throw new Error('Board unavailable')
  return response.json()
}

async function submit({key, action}) {
  const {sessionId, ticketId, ...body} = action
  let url = path
  if (sessionId) url += '/' + sessionId + '/tickets'
  if (ticketId) url += '/' + ticketId + '/cancel'
  const response = await fetch(url, {
    method: 'POST',
    body: JSON.stringify(body),
    headers: {'Content-Type': 'application/json', 'Idempotency-Key': key},
    signal: AbortSignal.timeout(12000)
  })
  if (response.status >= 500) throw new Error('Decision unknown')
  return {
    data: await response.json(),
    status: response.status,
    replayed: response.headers.get('Idempotency-Replayed') === 'true'
  }
}

export function openDesk() {
  return {readBoard, submit}
}
