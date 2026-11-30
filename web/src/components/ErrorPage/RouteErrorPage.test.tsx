import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { renderWithProviders } from '@/test/render'
import GlobalErrorPage from './GlobalErrorPage'
import RouteErrorPage from './RouteErrorPage'

const reportError = vi.hoisted(() => vi.fn())
vi.mock('@/common/Monitoring/rum', () => ({ reportError }))

describe('RouteErrorPage', () => {
  it('reports the error and retries the segment', async () => {
    const error = new Error('render failed')
    const retry = vi.fn()
    const { user } = renderWithProviders(
      <RouteErrorPage error={error} retry={retry} />,
    )

    expect(reportError).toHaveBeenCalledWith(error)
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    expect(retry).toHaveBeenCalled()
  })
})

describe('GlobalErrorPage', () => {
  it('reports the error and retries the root layout', async () => {
    const error = new Error('layout failed')
    const retry = vi.fn()
    render(<GlobalErrorPage error={error} retry={retry} />)

    expect(reportError).toHaveBeenCalledWith(error)
    expect(screen.getByTestId('global-error')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(retry).toHaveBeenCalled()
  })
})
