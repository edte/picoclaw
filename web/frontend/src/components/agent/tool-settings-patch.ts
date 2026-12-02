import {
  type CoreConfigForm,
  parseIntField,
  parseJSONObjectField,
  parseMultilineList,
} from "@/components/config/form-model"

function buildStringMapMergePatch(
  next: Record<string, string>,
  previous: Record<string, string>,
): Record<string, string | null> {
  const patch: Record<string, string | null> = { ...next }

  for (const key of Object.keys(previous)) {
    if (!(key in next)) {
      patch[key] = null
    }
  }

  return patch
}

export function buildMCPConfigPatch(
  form: CoreConfigForm,
  baseline: CoreConfigForm,
) {
  if (
    form.mcpEnabled &&
    form.mcpDiscoveryEnabled &&
    !form.mcpDiscoveryUseBM25 &&
    !form.mcpDiscoveryUseRegex
  ) {
    throw new Error(
      "MCP discovery requires at least one search method (BM25 or regex).",
    )
  }

  const mcpDiscoveryValidationEnabled =
    form.mcpEnabled && form.mcpDiscoveryEnabled
  const mcpDiscoveryPatch: Record<string, unknown> = {
    enabled: form.mcpDiscoveryEnabled,
    use_bm25: form.mcpDiscoveryUseBM25,
    use_regex: form.mcpDiscoveryUseRegex,
  }

  if (mcpDiscoveryValidationEnabled) {
    mcpDiscoveryPatch.ttl = parseIntField(
      form.mcpDiscoveryTTL,
      "MCP discovery ttl",
      {
        min: 1,
      },
    )
    mcpDiscoveryPatch.max_search_results = parseIntField(
      form.mcpDiscoveryMaxSearchResults,
      "MCP discovery max search results",
      { min: 1 },
    )
  }
  let mcpServersPatch: Record<string, Record<string, unknown> | null> = {}
  if (form.mcpEnabled) {
    const baselineServerNames = new Set(
      baseline.mcpServers
        .map((server) => server.name.trim())
        .filter((name) => name !== ""),
    )

    const normalizedServers = form.mcpServers
      .map((server) => ({
        ...server,
        name: server.name.trim(),
        url: server.url.trim(),
        command: server.command.trim(),
        envFile: server.envFile.trim(),
      }))
      .filter((server) => server.name !== "")

    const serverNameCounts = new Map<string, number>()
    for (const server of normalizedServers) {
      serverNameCounts.set(
        server.name,
        (serverNameCounts.get(server.name) ?? 0) + 1,
      )
    }

    const duplicateNames = Array.from(serverNameCounts.entries())
      .filter(([, count]) => count > 1)
      .map(([name]) => name)
      .sort((a, b) => a.localeCompare(b))

    if (duplicateNames.length > 0) {
      throw new Error(
        `MCP server names must be unique. Duplicates: ${duplicateNames.join(", ")}.`,
      )
    }

    const currentServerNames = new Set(
      normalizedServers.map((server) => server.name),
    )

    const removedServerEntries = Array.from(baselineServerNames)
      .filter((name) => !currentServerNames.has(name))
      .map((name) => [name, null] as const)

    const baselineServersByName = new Map(
      baseline.mcpServers
        .map((server) => ({
          ...server,
          name: server.name.trim(),
        }))
        .filter((server) => server.name !== "")
        .map((server) => [server.name, server] as const),
    )

    const upsertServerEntries = normalizedServers.map((server) => {
      const deferredPatch = { deferred: server.deferredOverride }
      const baselineServer = baselineServersByName.get(server.name)
      const shouldValidateServer = server.enabled

      if (server.type !== "stdio") {
        if (shouldValidateServer && server.url === "") {
          throw new Error(`MCP server ${server.name} requires a URL.`)
        }

        if (shouldValidateServer) {
          try {
            const parsedURL = new URL(server.url)
            if (
              parsedURL.protocol !== "http:" &&
              parsedURL.protocol !== "https:"
            ) {
              throw new Error("invalid protocol")
            }
          } catch {
            throw new Error(
              `MCP server ${server.name} requires a valid HTTP(S) URL.`,
            )
          }
        }

        const baselineHeaders = baselineServer
          ? parseJSONObjectField(
              baselineServer.headersText,
              `Saved MCP server ${server.name} headers`,
            )
          : {}

        return [
          server.name,
          {
            ...deferredPatch,
            enabled: server.enabled,
            type: server.type,
            url: server.url,
            headers: buildStringMapMergePatch(
              shouldValidateServer
                ? parseJSONObjectField(
                    server.headersText,
                    `MCP server ${server.name} headers`,
                  )
                : baselineHeaders,
              baselineHeaders,
            ),
            command: null,
            args: null,
            env: null,
            env_file: null,
          },
        ] as const
      }

      if (shouldValidateServer && server.command === "") {
        throw new Error(`MCP server ${server.name} requires a command.`)
      }

      const baselineEnv = baselineServer
        ? parseJSONObjectField(
            baselineServer.envText,
            `Saved MCP server ${server.name} env`,
          )
        : {}

      return [
        server.name,
        {
          ...deferredPatch,
          enabled: server.enabled,
          type: "stdio",
          command: server.command,
          args: parseMultilineList(server.argsText),
          env: buildStringMapMergePatch(
            shouldValidateServer
              ? parseJSONObjectField(
                  server.envText,
                  `MCP server ${server.name} env`,
                )
              : baselineEnv,
            baselineEnv,
          ),
          env_file: server.envFile === "" ? null : server.envFile,
          url: null,
          headers: null,
        },
      ] as const
    })

    mcpServersPatch = Object.fromEntries([
      ...upsertServerEntries,
      ...removedServerEntries,
    ])
  }

  return {
    mcp: {
      enabled: form.mcpEnabled,
      discovery: mcpDiscoveryPatch,
      servers: mcpServersPatch,
    },
  }
}

export function buildCommandConfigPatch(form: CoreConfigForm) {
  const cronExecTimeoutMinutes = parseIntField(
    form.cronExecTimeoutMinutes,
    "Cron exec timeout",
    { min: 0 },
  )
  const execConfigPatch: Record<string, unknown> = {
    enabled: form.execEnabled,
  }

  if (form.execEnabled) {
    execConfigPatch.allow_remote = form.allowRemote
    execConfigPatch.enable_deny_patterns = form.enableDenyPatterns
    execConfigPatch.custom_allow_patterns = parseMultilineList(
      form.customAllowPatternsText,
    )
    execConfigPatch.timeout_seconds = parseIntField(
      form.execTimeoutSeconds,
      "Exec timeout",
      { min: 0 },
    )

    if (form.enableDenyPatterns) {
      execConfigPatch.custom_deny_patterns = parseMultilineList(
        form.customDenyPatternsText,
      )
    }
  }

  return {
    exec: execConfigPatch,
    cron: {
      allow_command: form.allowCommand,
      exec_timeout_minutes: cronExecTimeoutMinutes,
    },
  }
}
