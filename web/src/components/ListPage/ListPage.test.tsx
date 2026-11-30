import type { TableColumn, TableDataRow } from '@patterninc/pattern-ui/table'
import { Tag } from '@patterninc/pattern-ui/tag'
import { screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { formatDateWithTimeZone, myTimezone } from '@/common/Services'
import { resourceStatusVariant } from '@/common/Services/status'
import { clusters } from '@/test/fixtures'
import { renderWithProviders } from '@/test/render'
import { withStableIds } from '@/test/snapshot'
import ListEmptyState from './ListEmptyState'
import ListPage from './ListPage'
import RowActionButton from './RowActionButton'

const columns: TableColumn[] = [
  { key: 'name', header: 'Name', sortable: true, minWidth: '200px' },
  { key: 'version', header: 'Version', sortable: true },
  { key: 'user', header: 'User', sortable: true },
  { key: 'created_at', header: 'Created At', sortable: true, wrap: 'nowrap' },
  { key: 'updated_at', header: 'Updated At', sortable: true, wrap: 'nowrap' },
  { key: 'status', header: 'Status', sortable: true },
  { key: 'actions', header: '', minWidth: '88px' },
]

const rows: TableDataRow[] = clusters.map((cluster) => ({
  name: cluster.name,
  version: cluster.version,
  user: cluster.user,
  created_at: formatDateWithTimeZone(cluster.created_at, myTimezone),
  updated_at: formatDateWithTimeZone(cluster.updated_at, myTimezone),
  actions: (
    <RowActionButton
      href={`/clusters/${cluster.id}`}
      qaTestId={`cluster-view-${cluster.id}`}
    >
      View
    </RowActionButton>
  ),
  _cellProps: {
    status: {
      tag: (
        <Tag variant={resourceStatusVariant(cluster.status)}>
          {cluster.status}
        </Tag>
      ),
    },
  },
  _qaTestId: `cluster-row-${cluster.id}`,
}))

const filters = <button type='button'>Filters</button>

describe('ListPage', () => {
  it('matches the snapshot with rows', () => {
    const { container } = renderWithProviders(
      <ListPage
        title='Clusters'
        resultCount='2'
        qaTestId='clusters-page'
        filters={filters}
        tableProps={{
          columns,
          rows,
          sortedColumn: 'name',
          sortDirection: 'asc',
          onSort: () => {},
          qaTestId: 'clusters-table',
        }}
      />,
    )

    expect(screen.getByText('2 results')).toBeInTheDocument()
    expect(withStableIds(container)).toMatchSnapshot()
  })

  it('matches the snapshot for the empty state', async () => {
    const onClearFilters = vi.fn()
    const { container, user } = renderWithProviders(
      <ListPage
        title='Clusters'
        resultCount='0'
        qaTestId='clusters-page'
        filters={filters}
        tableProps={{
          columns,
          rows: [],
          emptyState: <ListEmptyState onClearFilters={onClearFilters} />,
          qaTestId: 'clusters-table',
        }}
      />,
    )

    expect(withStableIds(container)).toMatchSnapshot()

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(onClearFilters).toHaveBeenCalledOnce()
  })

  it('omits the result count while the first page loads', () => {
    renderWithProviders(
      <ListPage
        title='Clusters'
        qaTestId='clusters-page'
        filters={filters}
        tableProps={{
          columns,
          rows: [],
          isLoading: true,
          qaTestId: 'clusters-table',
        }}
      />,
    )

    expect(screen.getByText('Clusters')).toBeInTheDocument()
    expect(screen.queryByText(/results/)).not.toBeInTheDocument()
  })
})
