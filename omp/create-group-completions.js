import { hasControlGroup, readGroupCompletions } from "./group.js"

export function createGroupCompletions(getLaunch) {
  const cacheByScope = new Map()

  function refresh(scope, cwd, { force = false } = {}) {
    if (!hasControlGroup(scope)) {
      cacheByScope.delete(scope.id)
      return
    }

    let entry = cacheByScope.get(scope.id)
    if (!entry) {
      entry = { checkedAt: 0 }
      cacheByScope.set(scope.id, entry)
    }
    if (entry.inProgress) {
      if (force) {
        return entry.inProgress.then(() => refresh(scope, cwd, { force }))
      }

      return entry.inProgress
    }
    if (!force && Date.now() - entry.checkedAt < GROUP_COMPLETION_MAX_AGE) return

    entry.inProgress = readGroupCompletions(scope, cwd, getLaunch())
      .then(
        (values) => {
          entry.values = values
        },
        () => {
          entry.values = undefined
        }
      )
      .finally(() => {
        entry.checkedAt = Date.now()
        entry.inProgress = undefined
      })
    return entry.inProgress
  }

  return {
    refresh,
    suggestions(scope) {
      return cacheByScope.get(scope.id)?.values
    },
  }
}

const GROUP_COMPLETION_MAX_AGE = 2_000

export default createGroupCompletions
