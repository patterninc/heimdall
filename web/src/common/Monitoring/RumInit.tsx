'use client'

import { useEffect } from 'react'

import type { RumConfig } from './config'
import { startRum } from './rum'

const RumInit = ({ config }: { config: RumConfig }) => {
  useEffect(() => {
    void startRum(config)
  }, [config])

  return null
}

export default RumInit
