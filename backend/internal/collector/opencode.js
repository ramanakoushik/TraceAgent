// TraceAgent plugin for OpenCode, written by "traceagent-collector setup".
// Remove it with "traceagent-collector uninstall". Changes here are overwritten.
import { spawn } from "node:child_process"

const COLLECTOR = "__TRACEAGENT_COLLECTOR__"

// Runs the collector once. It never rejects: recording must not disturb OpenCode.
const send = (kind, data) =>
  new Promise((resolve) => {
    try {
      const p = spawn(COLLECTOR, ["--event", kind, "--source", "opencode"], { stdio: ["pipe", "ignore", "ignore"], windowsHide: true, timeout: 10000 })
      p.on("error", resolve)
      p.on("close", resolve)
      p.stdin.on("error", () => {})
      p.stdin.end(JSON.stringify(data))
    } catch {
      resolve()
    }
  })

export const TraceAgent = async ({ client, directory }) => {
  const sessions = new Map() // session id -> { root, title, cwd }
  const texts = new Map() // message id -> Map(part id -> text), for replies in progress
  const seen = new Set() // tool states and messages already sent
  const used = new Set() // root sessions to close when OpenCode exits
  let queue = Promise.resolve()
  let last = 0

  // Work runs one item at a time, so events reach the collector in order.
  const later = (fn) => {
    queue = queue.then(fn).catch(() => {})
  }
  const once = (key) => !seen.has(key) && !!seen.add(key)

  const note = (info) => {
    const s = sessions.get(info.id) ?? {}
    s.root = info.parentID ? (sessions.get(info.parentID)?.root ?? info.parentID) : info.id
    s.cwd = info.directory ?? s.cwd
    // OpenCode names a session "New session - <time>" until it has a real title.
    s.title = /^(New|Child) session - \d/.test(info.title ?? "") ? undefined : info.title
    sessions.set(info.id, s)
    return s
  }
  // A subagent works in its own session; its events belong to the one that started it.
  const lookup = async (id) => {
    const known = sessions.get(id)
    if (known) return known
    const r = await client.session.get({ path: { id } }).catch(() => undefined)
    if (!r?.data) return { root: id }
    if (r.data.parentID) await lookup(r.data.parentID)
    return note(r.data)
  }
  const record = (kind, sessionID, data) => {
    const at = (last = Math.max(Date.now(), last + 1)) // distinct, so events keep their order
    later(async () => {
      const s = await lookup(sessionID)
      const sub = s.root !== sessionID
      if (sub && (kind === "prompt" || kind === "response" || kind === "session_start")) return
      const root = sub ? await lookup(s.root) : s
      used.add(s.root)
      await send(kind, { at, session_id: s.root, subagent: sub, cwd: s.cwd ?? directory, title: root.title, ...data })
    })
  }

  const onPart = (part) => {
    if (part.type === "text" && !part.synthetic && !part.ignored && part.time?.end) {
      if (!texts.has(part.messageID)) texts.set(part.messageID, new Map())
      texts.get(part.messageID).set(part.id, part.text)
    }
    if (part.type !== "tool") return
    const { status, input, metadata, error, output, time } = part.state
    const kind = { running: "tool", completed: "tool_result", error: "tool_error" }[status]
    if (!kind || !once(part.callID + kind)) return
    const exit = metadata?.exit
    const failed = status === "completed" && typeof exit === "number" && exit !== 0
    record(failed ? "tool_error" : kind, part.sessionID, {
      tool: part.tool, call_id: part.callID, input, start: time?.start, end: time?.end, exit,
      error: failed ? output : error,
      diff: metadata?.filediff?.patch ?? metadata?.diff,
    })
  }

  const onMessage = (m) => {
    if (m.role !== "assistant" || !m.time?.completed || !once(m.id)) return
    const agent = m.agent ?? m.mode, base = { model: m.modelID, agent, summary: !!m.summary }
    if (m.tokens && (m.tokens.input || m.tokens.output || m.tokens.cache?.read))
      record("request", m.sessionID, { ...base, tokens: m.tokens, cost: m.cost, start: m.time.created, end: m.time.completed })
    const text = [...(texts.get(m.id)?.values() ?? [])].join("\n").trim()
    texts.delete(m.id)
    if (text && !m.summary && m.finish !== "tool-calls") record("response", m.sessionID, { ...base, text })
  }

  const guard = (fn) => async (...args) => {
    try {
      fn(...args)
    } catch {}
  }
  return {
    "chat.message": guard((input, output) => {
      const parts = output.parts ?? []
      const text = parts.filter((p) => p.type === "text" && !p.synthetic && !p.ignored).map((p) => p.text).join("\n")
      const files = parts.filter((p) => p.type === "file").map((p) => p.source?.path ?? p.filename).filter(Boolean)
      if (text || files.length) record("prompt", input.sessionID, { model: input.model?.modelID ?? output.message?.model?.modelID, text, files })
    }),
    event: guard(({ event }) => {
      const p = event.properties
      if (event.type === "message.part.updated") onPart(p.part)
      else if (event.type === "message.updated") onMessage(p.info)
      else if (event.type === "session.updated") note(p.info)
      else if (event.type === "session.created") {
        note(p.info)
        record("session_start", p.info.id, {})
      }
    }),
    dispose: async () => {
      later(async () => {
        for (const id of used) await send("session_end", { at: Math.max(Date.now(), last + 1), session_id: id })
      })
      await Promise.race([queue, new Promise((r) => setTimeout(r, 5000).unref?.())])
    },
  }
}
