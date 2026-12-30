export interface LatestRequestGate {
  begin: () => number
  isCurrent: (requestSequence: number) => boolean
}

/**
 * Monotonic request gate for views that can launch overlapping requests.
 * Only the latest sequence may commit success, error, or loading state.
 */
export function createLatestRequestGate(): LatestRequestGate {
  let currentSequence = 0

  return {
    begin() {
      currentSequence += 1
      return currentSequence
    },
    isCurrent(requestSequence) {
      return requestSequence === currentSequence
    },
  }
}
