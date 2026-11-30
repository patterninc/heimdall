'use client'

import React from 'react'

import { useReportError } from '@/common/Monitoring/useReportError'

type GlobalErrorPageProps = {
  error: unknown
  retry: () => void
}

// Replaces the root layout, so it cannot use the pattern-ui providers from AppRoot.
const GlobalErrorPage = ({
  error,
  retry,
}: GlobalErrorPageProps): React.JSX.Element => {
  useReportError(error)

  return (
    <main
      className='flex min-h-screen flex-col items-center justify-center gap-4 p-4 text-center'
      qa-test-id='global-error'
    >
      <h1 className='text-xl font-semibold'>Something went wrong.</h1>
      <p>Heimdall could not load. Try again, or reload the page.</p>
      <button
        type='button'
        className='rounded border px-4 py-2'
        onClick={() => retry()}
      >
        Try again
      </button>
    </main>
  )
}

export default GlobalErrorPage
