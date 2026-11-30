import { connection } from 'next/server'

import { readRumConfig } from './config'
import RumInit from './RumInit'

// The image is configured when the container starts; `NEXT_PUBLIC_*` is inlined at build time, so the env is read per request.
const Monitoring = async () => {
  await connection()
  const config = readRumConfig()
  return config ? <RumInit config={config} /> : null
}

export default Monitoring
