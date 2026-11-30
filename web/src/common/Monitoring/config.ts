export const RUM_PRIVACY_LEVELS = [
  'mask',
  'mask-user-input',
  'mask-unless-allowlisted',
  'allow',
] as const

export type RumPrivacyLevel = (typeof RUM_PRIVACY_LEVELS)[number]

export type RumConfig = {
  applicationId: string
  clientToken: string
  site: string
  service: string
  env?: string
  version?: string
  sessionSampleRate: number
  sessionReplaySampleRate: number
  defaultPrivacyLevel: RumPrivacyLevel
}

export const RUM_DEFAULTS = {
  site: 'datadoghq.com',
  service: 'heimdall-web',
  sessionSampleRate: 100,
  sessionReplaySampleRate: 0,
  defaultPrivacyLevel: 'mask',
} as const satisfies Partial<RumConfig>

type Env = Record<string, string | undefined>

const read = (env: Env, key: string) => env[key]?.trim() || undefined

const readRate = (env: Env, key: string, fallback: number) => {
  const raw = read(env, key)
  if (raw === undefined) return fallback
  const rate = Number(raw)
  return Number.isFinite(rate) && rate >= 0 && rate <= 100 ? rate : fallback
}

const isPrivacyLevel = (value: string | undefined): value is RumPrivacyLevel =>
  RUM_PRIVACY_LEVELS.some((level) => level === value)

export const readRumConfig = (env: Env = process.env): RumConfig | null => {
  const applicationId = read(env, 'HEIMDALL_DD_RUM_APPLICATION_ID')
  const clientToken = read(env, 'HEIMDALL_DD_RUM_CLIENT_TOKEN')
  if (!applicationId || !clientToken) return null

  const privacyLevel = read(env, 'HEIMDALL_DD_RUM_DEFAULT_PRIVACY_LEVEL')

  return {
    applicationId,
    clientToken,
    site: read(env, 'HEIMDALL_DD_RUM_SITE') ?? RUM_DEFAULTS.site,
    service: read(env, 'HEIMDALL_DD_RUM_SERVICE') ?? RUM_DEFAULTS.service,
    env: read(env, 'HEIMDALL_DD_RUM_ENV'),
    version: read(env, 'HEIMDALL_DD_RUM_VERSION'),
    sessionSampleRate: readRate(
      env,
      'HEIMDALL_DD_RUM_SESSION_SAMPLE_RATE',
      RUM_DEFAULTS.sessionSampleRate,
    ),
    sessionReplaySampleRate: readRate(
      env,
      'HEIMDALL_DD_RUM_SESSION_REPLAY_SAMPLE_RATE',
      RUM_DEFAULTS.sessionReplaySampleRate,
    ),
    defaultPrivacyLevel: isPrivacyLevel(privacyLevel)
      ? privacyLevel
      : RUM_DEFAULTS.defaultPrivacyLevel,
  }
}
