import type { DatadogRum } from '@datadog/browser-rum'

import type { RumConfig } from './config'

const MAX_PENDING_ERRORS = 10

type BoundaryError = [error: unknown, context: object]

let rum: Promise<DatadogRum | undefined> | undefined
let pending: BoundaryError[] = []

// List filters live in the query string (nuqs), so drop it before events leave the browser.
const withoutQuery = (url: string) => url.split('?')[0]

export const startRum = (config: RumConfig) => {
  rum ??= import('@datadog/browser-rum')
    .then(({ datadogRum }) => {
      datadogRum.init({
        applicationId: config.applicationId,
        clientToken: config.clientToken,
        site: config.site,
        service: config.service,
        env: config.env,
        version: config.version,
        sessionSampleRate: config.sessionSampleRate,
        sessionReplaySampleRate: config.sessionReplaySampleRate,
        defaultPrivacyLevel: config.defaultPrivacyLevel,
        enablePrivacyForActionName: true,
        trackUserInteractions: true,
        trackResources: true,
        trackLongTasks: true,
        beforeSend: (event) => {
          event.view.url = withoutQuery(event.view.url)
          if (event.view.referrer)
            event.view.referrer = withoutQuery(event.view.referrer)
          if (event.type === 'resource')
            event.resource.url = withoutQuery(event.resource.url)
          return true
        },
      })
      pending.forEach(([error, context]) => datadogRum.addError(error, context))
      return datadogRum
    })
    .catch((error: unknown) => {
      console.warn('Heimdall: Datadog RUM did not start', error)
      return undefined
    })
    .finally(() => {
      pending = []
    })
  return rum
}

// An error boundary can render before RumInit hydrates, so early errors wait here until RUM starts.
export const reportError = (error: unknown) => {
  const digest =
    error instanceof Error && 'digest' in error ? error.digest : undefined
  const context = {
    source: 'nextjs-error-boundary',
    ...(digest ? { digest } : {}),
  }
  if (!rum) {
    if (pending.length < MAX_PENDING_ERRORS) pending.push([error, context])
    return undefined
  }
  return rum.then((started) => started?.addError(error, context))
}
