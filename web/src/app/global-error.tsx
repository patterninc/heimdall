'use client'

import GlobalErrorPage from '@/components/ErrorPage/GlobalErrorPage'
import './globals.css'

export default function GlobalError({
  error,
  retry,
}: {
  error: unknown
  retry: () => void
}) {
  return (
    <html lang='en'>
      <body>
        <GlobalErrorPage error={error} retry={retry} />
      </body>
    </html>
  )
}
