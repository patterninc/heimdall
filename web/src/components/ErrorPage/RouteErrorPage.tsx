'use client'

import { EmptyState } from '@patterninc/pattern-ui/empty-state'
import React from 'react'

import { useReportError } from '@/common/Monitoring/useReportError'

type RouteErrorPageProps = {
  error: unknown
  retry: () => void
}

const RouteErrorPage = ({
  error,
  retry,
}: RouteErrorPageProps): React.JSX.Element => {
  useReportError(error)

  return (
    <div className='flex flex-1 items-center justify-center p-4'>
      <EmptyState
        title='Something went wrong.'
        subtitle='This page could not load. Try again. If the problem continues, reload the page.'
        action={{ children: 'Try again', onClick: () => retry() }}
        qaTestId='route-error'
      />
    </div>
  )
}

export default RouteErrorPage
