// An old browser-login request may finish after the user has closed that
// session and started another. Keep each in-flight request tied to its own ID
// so its result cannot replace the new session's login evidence or timer.
export function createSessionPoller<T>(
  currentSessionID: () => string | undefined,
  read: (sessionID: string) => Promise<T>,
  apply: (result: T) => void | Promise<void>,
  fail: (error: unknown) => void,
  settled: () => void,
): { poll: () => Promise<void>; invalidate: () => void } {
  let generation = 0
  const inFlight = new Map<number, Promise<void>>()

  return {
    invalidate() { generation++ },
    poll() {
      const sessionID = currentSessionID()
      if (!sessionID) return Promise.resolve()
      const currentGeneration = generation
      const existing = inFlight.get(currentGeneration)
      if (existing) return existing

      const pending = (async () => {
        try {
          // Defer even a synchronous read failure until after inFlight is set.
          const result = await Promise.resolve().then(() => read(sessionID))
          if (generation === currentGeneration && currentSessionID() === sessionID) await apply(result)
        } catch (error) {
          if (generation === currentGeneration && currentSessionID() === sessionID) fail(error)
        } finally {
          inFlight.delete(currentGeneration)
          if (generation === currentGeneration && currentSessionID() === sessionID) settled()
        }
      })()
      inFlight.set(currentGeneration, pending)
      return pending
    },
  }
}
