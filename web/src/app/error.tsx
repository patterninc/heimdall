'use client'

import RouteErrorPage from '@/components/ErrorPage/RouteErrorPage'

export default function Error({
  error,
  retry,
}: {
  error: unknown
  retry: () => void
}) {
  return <RouteErrorPage error={error} retry={retry} />
}
