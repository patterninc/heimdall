import type { NextConfig } from 'next'

const nextConfig: NextConfig = {
  reactCompiler: true,

  experimental: {
    // Limits `next dev` / `next build` upgrade reminders (and the default `next upgrade --agent`
    // policy) to releases that fix a published security advisory, not every new minor/major.
    // Pinned explicitly so a change to Next.js's default doesn't silently widen it.
    agentUpgrade: 'security',
  },

  async rewrites() {
    const apiUrl = process.env.API_URL || 'http://localhost:9090'

    return [
      {
        source: '/api/v1/:path*',
        destination: `${apiUrl}/api/v1/:path*`,
      },
    ]
  },

  async headers() {
    return [
      {
        // Apply these headers to all routes
        source: '/:path*',
        headers: [
          { key: 'Access-Control-Allow-Credentials', value: 'true' },
          { key: 'Access-Control-Allow-Origin', value: '*' },
          {
            key: 'Access-Control-Allow-Methods',
            value: 'GET,DELETE,PATCH,POST,PUT,OPTIONS',
          },
          {
            key: 'Access-Control-Allow-Headers',
            value:
              'X-CSRF-Token, X-Requested-With, Accept, Accept-Version, Content-Length, Content-MD5, Content-Type, Date, X-Api-Version, Authorization, X-Pattern-User, X-Heimdall-User',
          },
        ],
      },
    ]
  },
}

export default nextConfig
