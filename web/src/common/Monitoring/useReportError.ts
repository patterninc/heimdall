import { useEffect } from 'react'

import { reportError } from './rum'

export const useReportError = (error: unknown) => {
  useEffect(() => {
    void reportError(error)
  }, [error])
}
