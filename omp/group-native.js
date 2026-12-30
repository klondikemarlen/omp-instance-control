import path from "node:path"

export const INSTALL_HELP = "Install or update the native ompi helper to use private-group control."

export function nativeInvocation(scope, cwd, launch) {
  const executable = launch?.native?.executable
  return {
    executable: typeof executable === "string" && path.isAbsolute(executable) ? executable : "ompi",
    options: {
      cwd,
      env: {
        ...process.env,
        PI_CONFIG_DIR: scope.configRoot,
        OMP_PROFILE: scope.profile,
        ...(scope.profile === "default" ? { PI_CODING_AGENT_DIR: scope.agentDir } : {}),
        // The slash command records its own usage.
        OMPI_USAGE: "0",
      },
    },
    args(verb, operands) {
      if (verb === "identity") {
        return ["control", verb, ...operands]
      }

      return ["control", verb, "--profile", scope.profile, ...operands]
    },
  }
}

export function safePrompt(text) {
  return text.replace(
    // eslint-disable-next-line no-control-regex -- Preserve line breaks, not terminal escapes.
    /[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/g,
    (character) => `\\u${character.charCodeAt(0).toString(16).padStart(4, "0")}`
  )
}

export function helperError(error, stderr, operation) {
  if (
    ["ENOENT", "EACCES", "ENOEXEC"].includes(error?.code) ||
    /use ['‘]ompi control help|unknown (?:command|action)|flag provided but not defined/i.test(
      stderr
    )
  ) {
    return new Error(INSTALL_HELP)
  }
  return new Error(safePrompt(stderr.trim()) || `Native ompi did not complete ${operation}.`)
}
