import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import App from './App'
import * as notificationCenterApi from './api/notification_center'
import { mockURLSearchParams, testData } from './test/utils'

// Mock the API module
vi.mock('./api/notification_center', () => ({
  getContactPreferences: vi.fn().mockResolvedValue({
    contact: {
      id: 'contact-123',
      email: 'test@example.com',
      first_name: 'John',
      last_name: 'Doe',
    },
    public_lists: [
      {
        id: 'newsletter',
        name: 'Newsletter',
        description: 'Weekly newsletter',
      },
    ],
    contact_lists: [
      {
        email: 'test@example.com',
        list_id: 'newsletter',
        list_name: 'Newsletter',
        status: 'active',
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      },
    ],
    logo_url: 'https://example.com/logo.png',
    website_url: 'https://example.com',
  }),
  subscribeToLists: vi.fn().mockResolvedValue({ success: true }),
  unsubscribeOneClick: vi.fn().mockResolvedValue({ success: true }),
  updateContactPreferences: vi.fn().mockResolvedValue({ success: true }),
  parseNotificationCenterParams: vi.fn(),
}))

describe('Notification Center App', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  // The footer link of every email (action=unsubscribe, and every email already sent
  // carries it) opens this page. Corporate link scanners (Microsoft Safe Links, Proofpoint,
  // Mimecast) and headless renderers open links, so loading the page must never
  // unsubscribe anyone: only the visitor's click on the card's button does.
  describe('Footer unsubscribe link (action=unsubscribe)', () => {
    const footerParams = { ...testData.validParams, action: 'unsubscribe' }
    const activeOn = (listId: string, listName: string) => ({
      email: testData.contact.email,
      list_id: listId,
      list_name: listName,
      status: 'active',
      created_at: '2024-01-01T00:00:00Z',
      updated_at: '2024-01-01T00:00:00Z',
    })

    beforeEach(() => {
      // An earlier test may leave an answer behind; clearAllMocks keeps those
      vi.mocked(notificationCenterApi.getContactPreferences).mockReset()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter', description: 'Weekly newsletter' }],
        contact_lists: [activeOn('newsletter', 'Newsletter')],
        logo_url: 'https://example.com/logo.png',
        website_url: 'https://example.com',
      })
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockReset()
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(footerParams)
      mockURLSearchParams(footerParams)
    })

    it('asks to confirm for the linked list and sends nothing that changes a subscription on load', async () => {
      // Fake timers so the assertion also covers work deferred past the render that shows
      // the card, not only what ran before it appeared
      vi.useFakeTimers({ shouldAdvanceTime: true })
      try {
        render(<App />)

        const card = await screen.findByTestId('confirm-unsubscribe')
        expect(within(card).getByText('Newsletter')).toBeInTheDocument()
        expect(within(card).getByText(/stop receiving emails from this list/i)).toBeInTheDocument()
        expect(
          within(card).getByRole('button', { name: 'Unsubscribe: Newsletter' })
        ).toBeEnabled()

        await act(() => vi.runAllTimersAsync())
        // A scanner that loads the page leaves the contact subscribed, and the page does
        // not claim otherwise
        expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
        expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
        expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
        expect(screen.queryByText('You have been unsubscribed from Newsletter.')).not.toBeInTheDocument()
        expect(screen.queryByRole('status')).not.toBeInTheDocument()
        expect(screen.getByTestId('confirm-unsubscribe')).toBeInTheDocument()
      } finally {
        vi.useRealTimers()
      }
    })

    it('unsubscribes with exactly one request when the visitor clicks, then shows the success banner', async () => {
      const user = userEvent.setup()
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()

      await user.click(within(card).getByRole('button', { name: 'Unsubscribe: Newsletter' }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledTimes(1)
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith({
        wid: testData.validParams.wid,
        email: testData.validParams.email,
        email_hmac: testData.validParams.email_hmac,
        lids: [testData.validParams.lid],
        mid: testData.validParams.mid,
      })
      expect(
        await screen.findByText('You have been unsubscribed from Newsletter.')
      ).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
      // The result is announced, and takes the focus the removed button had
      const banner = screen
        .getByText('You have been unsubscribed from Newsletter.')
        .closest('[role="status"]')
      expect(banner).not.toBeNull()
      expect(banner).toHaveFocus()
      // Nothing is sent again after the click
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledTimes(1)
    })

    it('shows only the linked list, before and after the click', async () => {
      const user = userEvent.setup()
      // Even if the answer carried other lists, the page shows none of them - the
      // server scopes its answer, and the page never renders a list section here
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [activeOn('newsletter', 'Newsletter'), activeOn('vip', 'VIP')],
        unsubscribe_list: { id: 'newsletter', name: 'Newsletter' },
      })
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      expect(within(card).getByText('Newsletter')).toBeInTheDocument()
      expect(screen.queryByText('VIP')).not.toBeInTheDocument()
      // The card's button is the only Unsubscribe on the page, and nothing can subscribe
      expect(screen.getAllByRole('button', { name: /unsubscribe/i })).toHaveLength(1)
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()

      await user.click(within(card).getByRole('button', { name: /unsubscribe/i }))

      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
      // The list stays on the page after the unsubscribe, with no toggle on it
      expect(screen.getByTestId('unsubscribe-list')).toHaveTextContent('Newsletter')
      expect(screen.queryByText('VIP')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^unsubscribe$/i })).not.toBeInTheDocument()
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
        expect.objectContaining({ lids: ['newsletter'] })
      )
    })

    it('asks the server for the link-scoped preferences', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).toHaveBeenCalledWith(
          expect.objectContaining({ action: 'unsubscribe', lid: 'newsletter' })
        )
      })
    })

    it('keeps the card and shows an error when the click fails, and a retry unsubscribes', async () => {
      const user = userEvent.setup()
      const mockUnsubscribe = vi.mocked(notificationCenterApi.unsubscribeOneClick)
      mockUnsubscribe.mockRejectedValueOnce(new Error('boom'))
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      expect(mockUnsubscribe).not.toHaveBeenCalled()
      await user.click(within(card).getByRole('button', { name: 'Unsubscribe: Newsletter' }))

      expect(await screen.findByRole('alert')).toHaveTextContent(
        'We could not unsubscribe you. Please try again.'
      )
      expect(mockUnsubscribe).toHaveBeenCalledTimes(1)
      const again = within(screen.getByTestId('confirm-unsubscribe')).getByRole('button', {
        name: 'Unsubscribe: Newsletter',
      })
      expect(again).toBeEnabled()

      await user.click(again)

      expect(mockUnsubscribe).toHaveBeenCalledTimes(2)
      expect(mockUnsubscribe).toHaveBeenLastCalledWith(
        expect.objectContaining({ lids: [testData.validParams.lid] })
      )
      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
    })

    it('keeps the same retry when the server answers success: false', async () => {
      const user = userEvent.setup()
      const mockUnsubscribe = vi.mocked(notificationCenterApi.unsubscribeOneClick)
      mockUnsubscribe.mockResolvedValue({ success: false })
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      await user.click(within(card).getByRole('button', { name: 'Unsubscribe: Newsletter' }))

      expect(await screen.findByRole('alert')).toHaveTextContent(/please try again/i)
      expect(
        within(screen.getByTestId('confirm-unsubscribe')).getByRole('button', {
          name: 'Unsubscribe: Newsletter',
        })
      ).toBeEnabled()
      expect(mockUnsubscribe).toHaveBeenCalledTimes(1)
    })

    it('does not unsubscribe a link that names no list on load either', async () => {
      const paramsWithoutLid = {
        wid: testData.validParams.wid,
        email: testData.validParams.email,
        email_hmac: testData.validParams.email_hmac,
        lname: testData.validParams.lname,
        mid: testData.validParams.mid,
        action: 'unsubscribe',
      }
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(paramsWithoutLid)
      mockURLSearchParams(paramsWithoutLid)

      render(<App />)

      expect(await screen.findByTestId('confirm-unsubscribe-all')).toBeInTheDocument()
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
    })

    it('tells a contact who already unsubscribed, instead of asking again', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
        contact_lists: [{ ...activeOn('newsletter', 'Newsletter'), status: 'unsubscribed' }],
      })
      render(<App />)

      expect(await screen.findByText(/already unsubscribed from this list/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
    })

    // The load performs the URL's action (none now), so nothing the visitor does may send
    // one: the only request that changes a subscription is the click on the button
    it('sends nothing after the visitor changes language, and loads the preferences once', async () => {
      const user = userEvent.setup()
      const mockUnsubscribe = vi.mocked(notificationCenterApi.unsubscribeOneClick)
      render(<App />)
      await screen.findByTestId('confirm-unsubscribe')

      await user.click(screen.getByRole('button', { name: /select language/i }))
      await user.click(screen.getByRole('menuitem', { name: 'Deutsch' }))
      await act(() => Promise.resolve())

      expect(mockUnsubscribe).not.toHaveBeenCalled()
      expect(notificationCenterApi.getContactPreferences).toHaveBeenCalledTimes(1)
    })
  })

  // The server redirects a GET on the List-Unsubscribe header URL here. Anti-spam
  // scanners fetch that URL on their own, so loading the page must never unsubscribe.
  describe('Confirm-unsubscribe action (List-Unsubscribe header link)', () => {
    const confirmParams = { ...testData.validParams, action: 'confirm_unsubscribe' }

    beforeEach(() => {
      // An earlier test leaves unsubscribeOneClick rejecting; clearAllMocks keeps that
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(confirmParams)
      mockURLSearchParams(confirmParams)
    })

    it('asks to confirm for the linked list without unsubscribing on load', async () => {
      // Fake timers so the assertion also covers work deferred past the render that shows
      // the card, not only what ran before it appeared
      vi.useFakeTimers({ shouldAdvanceTime: true })
      try {
        render(<App />)

        const prompt = await screen.findByTestId('confirm-unsubscribe')
        expect(within(prompt).getByText('Newsletter')).toBeInTheDocument()
        expect(within(prompt).getByText(/stop receiving emails from this list/i)).toBeInTheDocument()
        // Named after the list: the list's row has an "Unsubscribe" button too
        expect(
          within(prompt).getByRole('button', { name: 'Unsubscribe: Newsletter' })
        ).toBeInTheDocument()

        await act(() => vi.runAllTimersAsync())
        expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
        expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
        expect(screen.getByTestId('confirm-unsubscribe')).toBeInTheDocument()
      } finally {
        vi.useRealTimers()
      }
    })

    it('unsubscribes when the visitor confirms', async () => {
      const user = userEvent.setup()
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith({
        wid: testData.validParams.wid,
        email: testData.validParams.email,
        email_hmac: testData.validParams.email_hmac,
        lids: [testData.validParams.lid],
        mid: testData.validParams.mid,
      })
      expect(
        await screen.findByText('You have been unsubscribed from Newsletter.')
      ).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
      // The result is announced, and takes the focus the removed button had
      const banner = screen
        .getByText('You have been unsubscribed from Newsletter.')
        .closest('[role="status"]')
      expect(banner).not.toBeNull()
      expect(banner).toHaveFocus()
      // The list stays on the page, without a toggle or a way back in
      expect(screen.getByTestId('unsubscribe-list')).toHaveTextContent('Newsletter')
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^unsubscribe$/i })).not.toBeInTheDocument()
    })

    it('asks about and unsubscribes only the linked list when the contact has several', async () => {
      const user = userEvent.setup()
      const activeOn = (listId: string, listName: string) => ({
        email: testData.contact.email,
        list_id: listId,
        list_name: listName,
        status: 'active',
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      })
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        // Public, so the unsubscribed row offers Subscribe again (private lists don't)
        public_lists: [
          { id: 'newsletter', name: 'Newsletter' },
          { id: 'promotions', name: 'Promotions' },
        ],
        // The linked list is not the first one
        contact_lists: [activeOn('newsletter', 'Newsletter'), activeOn('promotions', 'Promotions')],
      })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...confirmParams,
        lid: 'promotions',
      })
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText('Promotions')).toBeInTheDocument()
      expect(within(prompt).queryByText('Newsletter')).not.toBeInTheDocument()

      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledTimes(1)
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
        expect.objectContaining({ lids: ['promotions'] })
      )
      expect(
        await screen.findByText('You have been unsubscribed from Promotions.')
      ).toBeInTheDocument()
      // The other list never appears, before or after confirming, and no toggle
      // offers a way back in
      expect(screen.queryByText('Newsletter')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^unsubscribe$/i })).not.toBeInTheDocument()
    })

    it('keeps the prompt and shows an error when the unsubscribe fails', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockRejectedValueOnce(new Error('boom'))
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(await screen.findByText(/please try again/i)).toBeInTheDocument()
      expect(screen.getByText(/please try again/i).closest('[role="alert"]')).not.toBeNull()
      expect(screen.getByTestId('confirm-unsubscribe')).toBeInTheDocument()
    })

    it('tells a contact who already unsubscribed, instead of asking again', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
        contact_lists: [
          {
            email: testData.contact.email,
            list_id: 'newsletter',
            list_name: 'Newsletter',
            status: 'unsubscribed',
            created_at: '2024-01-01T00:00:00Z',
            updated_at: '2024-01-01T00:00:00Z',
          },
        ],
      })
      render(<App />)

      expect(await screen.findByText(/already unsubscribed from this list/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
      // The list is named, with no resubscribe offered from an unsubscribe link
      expect(screen.getByTestId('unsubscribe-list')).toHaveTextContent('Newsletter')
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
    })

    it('says nothing about unsubscribing when the contact is on the list in another state', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [
          {
            email: testData.contact.email,
            list_id: 'newsletter',
            list_name: 'Newsletter',
            status: 'bounced',
            created_at: '2024-01-01T00:00:00Z',
            updated_at: '2024-01-01T00:00:00Z',
          },
        ],
      })
      render(<App />)

      expect(await screen.findByText('Newsletter')).toBeInTheDocument()
      expect(screen.queryByText(/already unsubscribed/i)).not.toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe')).not.toBeInTheDocument()
    })

    // Automations also email contacts who aren't on their list, with that list's header
    // link. Telling them they already unsubscribed would leave them receiving its emails.
    it('asks a contact who is not on the linked public list, and unsubscribes on confirm', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
        contact_lists: [],
      })
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText('Newsletter')).toBeInTheDocument()
      expect(screen.queryByText(/already unsubscribed/i)).not.toBeInTheDocument()

      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
        expect.objectContaining({ lids: ['newsletter'] })
      )
      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
    })

    // Marketing emails reach a contact whose double opt-in is still pending, so the header
    // link must let them out too: the row's own button would subscribe them instead
    it('asks a contact whose subscription is still pending, and unsubscribes on confirm', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
        contact_lists: [
          {
            email: testData.contact.email,
            list_id: 'newsletter',
            list_name: 'Newsletter',
            status: 'pending',
            created_at: '2024-01-01T00:00:00Z',
            updated_at: '2024-01-01T00:00:00Z',
          },
        ],
      })
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText('Newsletter')).toBeInTheDocument()

      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
        expect.objectContaining({ lids: ['newsletter'] })
      )
      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
    })

    it('asks a contact who is not on the linked private list, without showing its ID', async () => {
      const user = userEvent.setup()
      // The preferences carry neither the private list nor a row for it, and the
      // redirect link carries no lname either
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [],
      })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...confirmParams,
        lid: 'vipcustomers',
        lname: undefined,
      })
      render(<App />)

      // The page doesn't know the list's name, and its ID means nothing to the contact
      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText(/stop receiving emails from this list/i)).toBeInTheDocument()
      expect(within(prompt).queryByText(/vipcustomers/)).not.toBeInTheDocument()

      await user.click(within(prompt).getByRole('button', { name: /^unsubscribe$/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
        expect.objectContaining({ lids: ['vipcustomers'] })
      )
      // With no name to give, the banner stays nameless rather than half-naming it
      expect(await screen.findByText(/unsubscribed successfully/i)).toBeInTheDocument()
    })

    it('names a private list from the server even when the contact has no row on it', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [],
        unsubscribe_list: { id: 'vipcustomers', name: 'VIP Customers' },
      })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...confirmParams,
        lid: 'vipcustomers',
        lname: undefined,
      })
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText('VIP Customers')).toBeInTheDocument()

      await user.click(within(prompt).getByRole('button', { name: 'Unsubscribe: VIP Customers' }))

      expect(
        await screen.findByText('You have been unsubscribed from VIP Customers.')
      ).toBeInTheDocument()
    })

    it('offers no other list to act on while the prompt is open', async () => {
      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      // The prompt's button is the only Unsubscribe on the page: no other list is shown
      const buttons = screen.getAllByRole('button', { name: /unsubscribe/i })
      expect(buttons).toHaveLength(1)
      expect(prompt.contains(buttons[0])).toBe(true)
    })
  })

  // An unsubscribe link that names no list (a template may link "Unsubscribe" to the
  // notification center without a list): one action, and no list named anywhere
  describe('Unsubscribe action without a list', () => {
    const noListParams = {
      wid: testData.validParams.wid,
      email: testData.validParams.email,
      email_hmac: testData.validParams.email_hmac,
      mid: testData.validParams.mid,
    }

    beforeEach(() => {
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...noListParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...noListParams, action: 'unsubscribe' })
    })

    it('offers a single unsubscribe-from-everything action, and unsubscribes only on click', async () => {
      const user = userEvent.setup()
      // Even an answer full of lists changes nothing: none is named on the page
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
        contact_lists: [
          {
            email: testData.contact.email,
            list_id: 'newsletter',
            list_name: 'Newsletter',
            status: 'active',
            created_at: '2024-01-01T00:00:00Z',
            updated_at: '2024-01-01T00:00:00Z',
          },
        ],
      })
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe-all')
      expect(
        within(card).getByRole('button', { name: /unsubscribe from all marketing emails/i })
      ).toBeInTheDocument()
      // Opening the page unsubscribes nothing
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
      expect(screen.queryByText('Newsletter')).not.toBeInTheDocument()

      await user.click(
        within(card).getByRole('button', { name: /unsubscribe from all marketing emails/i })
      )

      // The request carries no list ids: the server finds the contact's own
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith({
        wid: noListParams.wid,
        email: noListParams.email,
        email_hmac: noListParams.email_hmac,
        lids: [],
        all: true,
        mid: noListParams.mid,
      })
      expect(await screen.findByText(/unsubscribed from all our marketing emails/i)).toBeInTheDocument()
      // Still nothing about any list
      expect(screen.queryByText('Newsletter')).not.toBeInTheDocument()
      expect(screen.queryByTestId('confirm-unsubscribe-all')).not.toBeInTheDocument()
    })

    // The casino sends account and payment mail itself: only marketing mail is ended
    it('says it ends marketing emails only, and that account emails still arrive', async () => {
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe-all')
      expect(card).toHaveTextContent(
        'You will stop receiving marketing emails from every list you are on. Account and payment emails still reach you.'
      )
      expect(within(card).getByRole('button')).toHaveTextContent(
        'Unsubscribe from all marketing emails'
      )
    })

    it('keeps the action available after a failure, so it can be tried again', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockRejectedValueOnce(new Error('boom'))
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe-all')
      await user.click(within(card).getByRole('button'))
      expect(await screen.findByRole('alert')).toHaveTextContent(
        'We could not unsubscribe you. Please try again.'
      )

      await user.click(within(screen.getByTestId('confirm-unsubscribe-all')).getByRole('button'))
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledTimes(2)
      expect(
        await screen.findByText('You have been unsubscribed from all our marketing emails.')
      ).toBeInTheDocument()
    })

    it('asks the server for preferences scoped to no list', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).toHaveBeenCalledWith(
          expect.objectContaining({ action: 'unsubscribe' })
        )
      })
      const request = mockGetPreferences.mock.calls[0][0]
      expect(request.lid).toBeUndefined()
    })
  })

  // New unsubscribe links carry the list-scoped token (ut) instead of the email
  // HMAC. The page authenticates every call with it, never with an email_hmac it
  // does not have, and shows only the one list the token signs.
  describe('Unsubscribe links with a list-scoped token', () => {
    const token = 'list-scoped-token'
    const tokenParams = {
      wid: testData.validParams.wid,
      email: testData.validParams.email,
      ut: token,
      lid: 'newsletter',
      lname: 'Newsletter',
      mid: testData.validParams.mid,
    }

    beforeEach(() => {
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
    })

    it('never subscribes when a token link is edited to action=confirm on another list', async () => {
      const edited = { ...tokenParams, action: 'confirm', lid: 'public-list-b' }
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(edited)
      mockURLSearchParams(edited as Record<string, string>)

      render(<App />)

      await waitFor(() => {
        expect(notificationCenterApi.getContactPreferences).toHaveBeenCalled()
      })
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
    })

    it('unsubscribes with the token on the click and never on load, never with an email_hmac', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...tokenParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...tokenParams, action: 'unsubscribe' } as Record<string, string>)

      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()

      await user.click(within(card).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledTimes(1)
      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith({
        wid: tokenParams.wid,
        email: tokenParams.email,
        ut: token,
        lids: ['newsletter'],
        mid: tokenParams.mid,
      })
      const request = vi.mocked(notificationCenterApi.unsubscribeOneClick).mock.calls[0][0]
      expect(request.email_hmac).toBeUndefined()
    })

    it('shows only the linked list, before and after the click', async () => {
      const user = userEvent.setup()
      const activeOn = (listId: string, listName: string) => ({
        email: testData.contact.email,
        list_id: listId,
        list_name: listName,
        status: 'active',
        created_at: '2024-01-01T00:00:00Z',
        updated_at: '2024-01-01T00:00:00Z',
      })
      // Even an answer that carried other lists changes nothing: the page renders
      // no list section in this mode at all
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [activeOn('newsletter', 'Newsletter'), activeOn('vip', 'VIP')],
        unsubscribe_list: { id: 'newsletter', name: 'Newsletter' },
      })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...tokenParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...tokenParams, action: 'unsubscribe' } as Record<string, string>)

      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      expect(within(card).getByText('Newsletter')).toBeInTheDocument()
      expect(screen.queryByText('VIP')).not.toBeInTheDocument()

      await user.click(within(card).getByRole('button', { name: /unsubscribe/i }))

      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
      expect(screen.getByTestId('unsubscribe-list')).toHaveTextContent('Newsletter')
      expect(screen.queryByText('VIP')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /^unsubscribe$/i })).not.toBeInTheDocument()
    })

    it('asks the server for preferences with the token, and no email_hmac', async () => {
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...tokenParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...tokenParams, action: 'unsubscribe' } as Record<string, string>)

      render(<App />)

      await waitFor(() => {
        expect(notificationCenterApi.getContactPreferences).toHaveBeenCalledWith(
          expect.objectContaining({ ut: token, lid: 'newsletter' })
        )
      })
      const request = vi.mocked(notificationCenterApi.getContactPreferences).mock.calls[0][0]
      expect(request.email_hmac).toBeUndefined()
    })

    // The List-Unsubscribe header link redirects here with the token; confirming
    // must post it too
    it('confirms with the token when the header link was opened in a browser', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...tokenParams,
        action: 'confirm_unsubscribe',
      })
      mockURLSearchParams({ ...tokenParams, action: 'confirm_unsubscribe' } as Record<string, string>)

      render(<App />)

      const prompt = await screen.findByTestId('confirm-unsubscribe')
      expect(within(prompt).getByText('Newsletter')).toBeInTheDocument()
      expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()

      await user.click(within(prompt).getByRole('button', { name: /unsubscribe/i }))

      expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith({
        wid: tokenParams.wid,
        email: tokenParams.email,
        ut: token,
        lids: ['newsletter'],
        mid: tokenParams.mid,
      })
      expect(await screen.findByText('You have been unsubscribed from Newsletter.')).toBeInTheDocument()
    })

    // The token authorizes its one unsubscribe and nothing else: a language or
    // timezone change must not fire a preference write the token cannot authorize
    it('writes no preferences the token cannot authorize, even after interactions', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [],
      })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...tokenParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...tokenParams, action: 'unsubscribe' } as Record<string, string>)

      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe')
      await user.click(within(card).getByRole('button', { name: /unsubscribe/i }))
      await screen.findByText('You have been unsubscribed from Newsletter.')

      await user.click(screen.getByRole('button', { name: /select language/i }))
      await user.click(screen.getByRole('menuitem', { name: 'Deutsch' }))
      await act(() => Promise.resolve())

      expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
      // The visitor's language choice still applies to the page they see
      expect(screen.getByRole('button', { name: /select language/i })).toBeInTheDocument()
    })
  })

  // The workspace decides who joins a private list: the server refuses a subscribe, so
  // the page must not offer one
  describe('Private lists', () => {
    it('lets the contact leave a private list and offers no way back in', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(testData.validParams)
      mockURLSearchParams(testData.validParams)
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce({
        contact: testData.contact,
        public_lists: [],
        contact_lists: [
          {
            email: testData.contact.email,
            list_id: 'vip',
            list_name: 'VIP',
            status: 'active',
            created_at: '2024-01-01T00:00:00Z',
            updated_at: '2024-01-01T00:00:00Z',
          },
        ],
      })
      render(<App />)

      await user.click(await screen.findByRole('button', { name: /^unsubscribe$/i }))

      await waitFor(() => {
        expect(notificationCenterApi.unsubscribeOneClick).toHaveBeenCalledWith(
          expect.objectContaining({ lids: ['vip'] })
        )
      })
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      // Translated, not the raw "unsubscribed" status
      expect(screen.getByRole('button', { name: 'Unsubscribed' })).toBeDisabled()
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
    })
  })

  // The confirmation email of a double opt-in list links here (action=confirm). Scanners and
  // headless renderers open every link of a message, so loading the page must never
  // subscribe anyone: only the visitor's click on the card's button does.
  describe('Double opt-in confirmation link (action=confirm)', () => {
    const confirmParams = { ...testData.validParams, action: 'confirm' }
    const rowOn = (status: string) => ({
      email: testData.contact.email,
      list_id: 'newsletter',
      list_name: 'Newsletter',
      status,
      created_at: '2024-01-01T00:00:00Z',
      updated_at: '2024-01-01T00:00:00Z',
    })
    const preferencesWith = (status: string | null) => ({
      contact: testData.contact,
      public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
      contact_lists: status ? [rowOn(status)] : [],
    })

    beforeEach(() => {
      // Earlier tests leave answers and rejections behind; clearAllMocks keeps those
      vi.mocked(notificationCenterApi.subscribeToLists).mockReset()
      vi.mocked(notificationCenterApi.subscribeToLists).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.getContactPreferences).mockReset()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue(preferencesWith('pending'))
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(confirmParams)
      mockURLSearchParams(confirmParams)
    })

    afterEach(() => {
      // Put back what the module mock answers by default, for the tests that follow
      vi.mocked(notificationCenterApi.subscribeToLists).mockReset()
      vi.mocked(notificationCenterApi.subscribeToLists).mockResolvedValue({ success: true })
      vi.mocked(notificationCenterApi.getContactPreferences).mockReset()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue({
        contact: {
          id: 'contact-123',
          email: 'test@example.com',
          first_name: 'John',
          last_name: 'Doe',
        },
        public_lists: [{ id: 'newsletter', name: 'Newsletter', description: 'Weekly newsletter' }],
        contact_lists: [rowOn('active')],
        logo_url: 'https://example.com/logo.png',
        website_url: 'https://example.com',
      })
    })

    it('asks to confirm for the linked list and subscribes nobody on load', async () => {
      // Fake timers so the assertion also covers work deferred past the render that shows
      // the card, not only what ran before it appeared
      vi.useFakeTimers({ shouldAdvanceTime: true })
      try {
        render(<App />)

        const card = await screen.findByTestId('confirm-subscription')
        expect(within(card).getByText('Newsletter')).toBeInTheDocument()
        expect(
          within(card).getByText('Do you want to confirm your subscription to this list?')
        ).toBeInTheDocument()
        expect(within(card).getByRole('button', { name: 'Confirm subscription' })).toBeEnabled()

        await act(() => vi.runAllTimersAsync())
        // A scanner that loads the page leaves the contact pending, and the page does not
        // claim otherwise
        expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
        expect(notificationCenterApi.unsubscribeOneClick).not.toHaveBeenCalled()
        expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
        expect(screen.queryByText(/subscription confirmed successfully/i)).not.toBeInTheDocument()
        expect(screen.queryByRole('status')).not.toBeInTheDocument()
        expect(screen.getByTestId('confirm-subscription')).toBeInTheDocument()
      } finally {
        vi.useRealTimers()
      }
    })

    it('offers one way to subscribe to the linked list while the card is open', async () => {
      render(<App />)

      await screen.findByTestId('confirm-subscription')
      // The card is that list's row: no second Subscribe button beside the Confirm button
      expect(screen.queryByRole('button', { name: /^subscribe$/i })).not.toBeInTheDocument()
      expect(screen.getAllByRole('button', { name: /confirm subscription/i })).toHaveLength(1)
    })

    it('subscribes with exactly one request when the visitor clicks, then shows the success banner', async () => {
      const user = userEvent.setup()
      render(<App />)

      const card = await screen.findByTestId('confirm-subscription')
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()

      await user.click(within(card).getByRole('button', { name: 'Confirm subscription' }))

      expect(notificationCenterApi.subscribeToLists).toHaveBeenCalledTimes(1)
      expect(notificationCenterApi.subscribeToLists).toHaveBeenCalledWith({
        workspace_id: testData.validParams.wid,
        contact: {
          id: '',
          email: testData.validParams.email,
          email_hmac: testData.validParams.email_hmac,
        },
        list_ids: [testData.validParams.lid],
      })
      expect(await screen.findByText(/subscription confirmed successfully/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-subscription')).not.toBeInTheDocument()
      // The result is announced, and takes the focus the removed button had
      const banner = screen.getByText(/subscription confirmed successfully/i).closest('[role="status"]')
      expect(banner).not.toBeNull()
      expect(banner).toHaveFocus()
      // The list now reads as the contact's own, and nothing is sent again
      expect(screen.getByRole('button', { name: /^unsubscribe$/i })).toBeInTheDocument()
      expect(notificationCenterApi.subscribeToLists).toHaveBeenCalledTimes(1)
    })

    it('keeps the card and shows the failure when the click fails, and a retry subscribes', async () => {
      const user = userEvent.setup()
      const mockSubscribe = vi.mocked(notificationCenterApi.subscribeToLists)
      mockSubscribe.mockRejectedValueOnce(new Error('Subscribe failed'))
      render(<App />)

      const card = await screen.findByTestId('confirm-subscription')
      await user.click(within(card).getByRole('button', { name: 'Confirm subscription' }))

      expect(await screen.findByText(/failed to confirm subscription/i)).toBeInTheDocument()
      expect(screen.getByRole('alert')).toBeInTheDocument()
      expect(mockSubscribe).toHaveBeenCalledTimes(1)
      const again = within(screen.getByTestId('confirm-subscription')).getByRole('button', {
        name: 'Confirm subscription',
      })
      expect(again).toBeEnabled()

      await user.click(again)

      expect(mockSubscribe).toHaveBeenCalledTimes(2)
      expect(await screen.findByText(/subscription confirmed successfully/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-subscription')).not.toBeInTheDocument()
    })

    it('keeps the same retry when the server answers success: false', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.subscribeToLists).mockResolvedValue({ success: false })
      render(<App />)

      const card = await screen.findByTestId('confirm-subscription')
      await user.click(within(card).getByRole('button', { name: 'Confirm subscription' }))

      expect(await screen.findByText(/failed to confirm subscription/i)).toBeInTheDocument()
      expect(screen.getByTestId('confirm-subscription')).toBeInTheDocument()
    })

    it('asks a contact with no row on the list, and one who unsubscribed, and subscribes on the click only', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue(preferencesWith('unsubscribed'))
      render(<App />)

      const card = await screen.findByTestId('confirm-subscription')
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
      await user.click(within(card).getByRole('button', { name: 'Confirm subscription' }))
      expect(notificationCenterApi.subscribeToLists).toHaveBeenCalledTimes(1)
    })

    it('says a contact who already confirmed is confirmed, without asking or subscribing', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue(preferencesWith('active'))
      render(<App />)

      expect(await screen.findByText(/subscription confirmed successfully/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-subscription')).not.toBeInTheDocument()
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
    })

    it('does not ask a bounced or complained contact to subscribe', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue(preferencesWith('bounced'))
      render(<App />)

      expect(await screen.findByText(/welcome/i)).toBeInTheDocument()
      expect(screen.queryByTestId('confirm-subscription')).not.toBeInTheDocument()
      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
    })

    // The token of an unsubscribe link authorises one unsubscribe: an edited action must not
    // subscribe anyone, on load or on any click - and no card is offered to click
    it('never subscribes from a link that carries an unsubscribe token, on load or on a click', async () => {
      const user = userEvent.setup()
      const edited = {
        wid: testData.validParams.wid,
        email: testData.validParams.email,
        ut: 'list-scoped-token',
        lid: 'newsletter',
        lname: 'Newsletter',
        mid: testData.validParams.mid,
        action: 'confirm',
      }
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(edited)
      mockURLSearchParams(edited)
      render(<App />)

      await waitFor(() => {
        expect(notificationCenterApi.getContactPreferences).toHaveBeenCalled()
      })
      await screen.findByTestId('unsubscribe-list')
      expect(screen.queryByTestId('confirm-subscription')).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /confirm/i })).not.toBeInTheDocument()

      // Every button of the page, clicked: none subscribes
      for (const button of screen.getAllByRole('button')) {
        await user.click(button)
      }
      await act(() => Promise.resolve())

      expect(notificationCenterApi.subscribeToLists).not.toHaveBeenCalled()
    })
  })

  describe('Preview mode', () => {
    it('should detect preview mode with mid=preview', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue({
        ...testData.previewParams,
      })

      mockURLSearchParams(testData.previewParams)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).not.toHaveBeenCalled()
      })
    })

    it('should detect preview mode with test email john.doe@example.com', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.previewParams)

      mockURLSearchParams(testData.previewParams)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).not.toHaveBeenCalled()
      })
    })

    it('should detect preview mode with email_hmac=abc123', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.previewParams)

      mockURLSearchParams(testData.previewParams)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).not.toHaveBeenCalled()
      })
    })
  })

  describe('Missing parameters', () => {
    it('should show error when required parameters are missing', async () => {
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(null)

      mockURLSearchParams({})

      render(<App />)

      await waitFor(() => {
        expect(screen.getByText(/missing/i)).toBeInTheDocument()
      })
    })
  })

  describe('Normal notification center loading', () => {
    it('should load contact preferences when valid params are provided', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.validParams)

      mockURLSearchParams(testData.validParams)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).toHaveBeenCalledWith({
          workspace_id: testData.validParams.wid,
          email: testData.validParams.email,
          email_hmac: testData.validParams.email_hmac,
        })
      })
    })

    it('should display contact name after loading', async () => {
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.validParams)

      mockURLSearchParams(testData.validParams)

      render(<App />)

      await waitFor(() => {
        expect(screen.getByText(/Welcome/i)).toBeInTheDocument()
        expect(screen.getByText(/John/i)).toBeInTheDocument()
      })
    })
  })

  describe('Manual unsubscribe via UI', () => {
    it('should call unsubscribeOneClick when clicking unsubscribe button', async () => {
      const user = userEvent.setup()
      const mockUnsubscribe = vi.mocked(notificationCenterApi.unsubscribeOneClick)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.validParams)
      mockURLSearchParams(testData.validParams)

      render(<App />)

      // Wait for the component to load by finding unsubscribe button
      const unsubscribeButtons = await screen.findAllByRole('button', { name: /unsubscribe/i })
      expect(unsubscribeButtons.length).toBeGreaterThan(0)

      // Click the first unsubscribe button
      await user.click(unsubscribeButtons[0])

      await waitFor(() => {
        expect(mockUnsubscribe).toHaveBeenCalled()
      })
    })
  })

  describe('Manual subscribe via UI (Bug #181)', () => {
    it('should include email_hmac in subscribe payload for private list support', async () => {
      const user = userEvent.setup()
      const mockSubscribe = vi.mocked(notificationCenterApi.subscribeToLists)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)

      // Mock preferences with an unsubscribed list to show Subscribe button
      mockGetPreferences.mockResolvedValue({
        contact: {
          id: 'contact-123',
          email: 'test@example.com',
          first_name: 'John',
          last_name: 'Doe',
        },
        public_lists: [
          {
            id: 'announcements',
            name: 'Announcements',
            description: 'Important updates',
          },
        ],
        contact_lists: [], // No subscriptions - will show Subscribe buttons
        logo_url: 'https://example.com/logo.png',
        website_url: 'https://example.com',
      })

      mockParseParams.mockReturnValue(testData.validParams)
      mockURLSearchParams(testData.validParams)

      render(<App />)

      // Wait for the component to load by finding subscribe button
      const subscribeButtons = await screen.findAllByRole('button', { name: /subscribe/i })
      expect(subscribeButtons.length).toBeGreaterThan(0)

      // Click the first subscribe button
      await user.click(subscribeButtons[0])

      await waitFor(() => {
        expect(mockSubscribe).toHaveBeenCalled()
      })

      // CRITICAL: Verify email_hmac is included in the contact object
      // This is the fix for Bug #181 - manual subscribe must include email_hmac
      const callArgs = mockSubscribe.mock.calls[0][0]
      expect(callArgs.contact.email_hmac).toBe(testData.validParams.email_hmac)
    })
  })

  describe('URL parameter parsing', () => {
    it('should handle URL with all required parameters', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.validParams)

      mockURLSearchParams(testData.validParams)

      render(<App />)

      await waitFor(() => {
        expect(mockGetPreferences).toHaveBeenCalled()
      })
    })

    it('should handle URL with action parameter', async () => {
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue({
        ...testData.validParams,
        action: 'unsubscribe',
      })

      mockURLSearchParams({
        ...testData.validParams,
        action: 'unsubscribe',
      })

      render(<App />)

      await waitFor(() => {
        expect(mockParseParams).toHaveBeenCalled()
      })
    })
  })

  // The browser's language and timezone are saved on the visitor's first click, tap or key
  // press, never on load: email security scanners open these links in real browsers.
  describe('Preference sync on first interaction', () => {
    const browserTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone
    const credentials = {
      workspace_id: testData.validParams.wid,
      email: testData.validParams.email,
      email_hmac: testData.validParams.email_hmac,
    }
    const preferences = (contact: { language?: string; timezone?: string } = {}) => ({
      contact: { ...testData.contact, ...contact },
      public_lists: [],
      contact_lists: [],
    })

    beforeEach(() => {
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(testData.validParams)
      vi.mocked(notificationCenterApi.updateContactPreferences).mockResolvedValue({ success: true })
      mockURLSearchParams(testData.validParams)
    })

    it('saves nothing on load, even once every pending timer has run', async () => {
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(preferences())
      vi.useFakeTimers({ shouldAdvanceTime: true })
      try {
        render(<App />)
        expect(await screen.findByText(/Welcome/i)).toBeInTheDocument()

        await act(() => vi.runAllTimersAsync())
        expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
      } finally {
        vi.useRealTimers()
      }
    })

    it("saves the browser's language and timezone once, on the first click", async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(preferences())
      render(<App />)
      await screen.findByText(/Welcome/i)

      await user.click(document.body)

      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)
      })
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledWith({
        ...credentials,
        language: 'en',
        timezone: browserTimezone,
      })

      // Later interactions save nothing more
      await user.click(document.body)
      await user.keyboard('{Tab}')
      await act(() => Promise.resolve())
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)
    })

    it('counts a key press as the first interaction', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(preferences())
      render(<App />)
      await screen.findByText(/Welcome/i)

      await user.keyboard('{Tab}')

      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)
      })
    })

    it('saves once loaded when the visitor interacted while the page was loading', async () => {
      const user = userEvent.setup()
      let finishLoading: (value: ReturnType<typeof preferences>) => void = () => {}
      vi.mocked(notificationCenterApi.getContactPreferences).mockReturnValueOnce(
        new Promise((resolve) => {
          finishLoading = resolve
        })
      )
      render(<App />)

      await user.click(document.body)
      expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()

      finishLoading(preferences())
      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledWith({
          ...credentials,
          language: 'en',
          timezone: browserTimezone,
        })
      })
    })

    it('does not save a language the contact already has', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(
        preferences({ language: 'fr' })
      )
      render(<App />)
      await screen.findByText(/Welcome/i)

      await user.click(document.body)

      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)
      })
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledWith({
        ...credentials,
        timezone: browserTimezone,
      })
    })

    it('saves nothing when the contact already has a language and the same timezone', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(
        preferences({ language: 'fr', timezone: browserTimezone })
      )
      render(<App />)
      await screen.findByText(/Welcome/i)

      await user.click(document.body)
      await act(() => Promise.resolve())

      expect(notificationCenterApi.updateContactPreferences).not.toHaveBeenCalled()
    })

    it("saves the visitor's language choice after the detected one, so the choice wins", async () => {
      const user = userEvent.setup()
      let finishDetectedWrite: (value: { success: boolean }) => void = () => {}
      vi.mocked(notificationCenterApi.updateContactPreferences).mockReturnValueOnce(
        new Promise((resolve) => {
          finishDetectedWrite = resolve
        })
      )
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(preferences())
      render(<App />)
      await screen.findByText(/Welcome/i)

      // Opening the language menu is the first interaction: the detected preferences go out
      await user.click(screen.getByRole('button', { name: /select language/i }))
      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)
      })
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenLastCalledWith(
        expect.objectContaining({ language: 'en' })
      )

      // The choice waits for that write rather than racing it
      await user.click(screen.getByRole('menuitem', { name: 'Deutsch' }))
      await act(() => Promise.resolve())
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(1)

      finishDetectedWrite({ success: true })
      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(2)
      })
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenLastCalledWith({
        ...credentials,
        language: 'de',
      })
    })

    it("still saves the visitor's language choice when the detected write failed", async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.updateContactPreferences).mockRejectedValueOnce(
        new Error('Network error')
      )
      vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValueOnce(preferences())
      render(<App />)
      await screen.findByText(/Welcome/i)

      await user.click(screen.getByRole('button', { name: /select language/i }))
      await user.click(screen.getByRole('menuitem', { name: 'Deutsch' }))

      await waitFor(() => {
        expect(notificationCenterApi.updateContactPreferences).toHaveBeenCalledTimes(2)
      })
      expect(notificationCenterApi.updateContactPreferences).toHaveBeenLastCalledWith({
        ...credentials,
        language: 'de',
      })
    })
  })

  describe('Error handling', () => {
    it('should handle API errors gracefully', async () => {
      const mockGetPreferences = vi.mocked(notificationCenterApi.getContactPreferences)
      const mockParseParams = vi.mocked(notificationCenterApi.parseNotificationCenterParams)

      mockParseParams.mockReturnValue(testData.validParams)
      mockGetPreferences.mockRejectedValue(new Error('API Error'))

      mockURLSearchParams(testData.validParams)

      render(<App />)

      await waitFor(() => {
        // Both "Error" (heading) and "API Error" (message) contain the word "error"
        const errorTexts = screen.getAllByText(/error/i)
        expect(errorTexts.length).toBeGreaterThan(0)
      })
    })
  })
})

// What the unsubscribe page shows and how its one action looks and is named
describe('Unsubscribe page presentation', () => {
  const listParams = { ...testData.validParams, action: 'confirm_unsubscribe' }
  const noListParams = {
    wid: testData.validParams.wid,
    email: testData.validParams.email,
    email_hmac: testData.validParams.email_hmac,
    mid: testData.validParams.mid,
    action: 'unsubscribe',
  }

  beforeEach(() => {
    vi.mocked(notificationCenterApi.unsubscribeOneClick).mockReset()
    vi.mocked(notificationCenterApi.unsubscribeOneClick).mockResolvedValue({ success: true })
    // An earlier test leaves the preferences call rejecting; clearAllMocks keeps that
    vi.mocked(notificationCenterApi.getContactPreferences).mockReset()
    vi.mocked(notificationCenterApi.getContactPreferences).mockResolvedValue({
      contact: testData.contact,
      public_lists: [{ id: 'newsletter', name: 'Newsletter' }],
      contact_lists: [
        {
          email: testData.contact.email,
          list_id: 'newsletter',
          list_name: 'Newsletter',
          status: 'active',
          created_at: '2024-01-01T00:00:00Z',
          updated_at: '2024-01-01T00:00:00Z',
        },
      ],
      unsubscribe_list: { id: 'newsletter', name: 'Newsletter' },
    })
  })

  describe('the result banner', () => {
    beforeEach(() => {
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue({
        ...testData.validParams,
        action: 'unsubscribe',
      })
      mockURLSearchParams({ ...testData.validParams, action: 'unsubscribe' })
    })

    // The banner follows the visitor's click on the card's button: the page never
    // reports an unsubscribe nobody asked for
    const clickUnsubscribe = async () => {
      const user = userEvent.setup()
      const card = await screen.findByTestId('confirm-unsubscribe')
      await user.click(within(card).getByRole('button'))
    }

    // The outcome sentence is the heading; a generic "Success!" above it only said less
    it('leads with the outcome sentence, not with the word Success', async () => {
      render(<App />)
      await clickUnsubscribe()

      const banner = (await screen.findByText('You have been unsubscribed from Newsletter.')).closest(
        '[role="status"]'
      ) as HTMLElement
      expect(banner).not.toBeNull()
      expect(banner).toHaveTextContent(/^You have been unsubscribed from Newsletter\.$/)
      expect(within(banner).getByText('You have been unsubscribed from Newsletter.').parentElement).toHaveClass(
        'font-medium'
      )
      expect(screen.queryByText(/success!/i)).not.toBeInTheDocument()
    })

    it('marks success and failure with a drawn icon hidden from readers, not a glyph in the text', async () => {
      render(<App />)
      expect(await screen.findByTestId('confirm-unsubscribe')).toBeInTheDocument()
      expect(screen.queryByTestId('outcome-success')).not.toBeInTheDocument()
      await clickUnsubscribe()
      const success = await screen.findByTestId('outcome-success')
      expect(success).toHaveAttribute('aria-hidden', 'true')
      expect(success.closest('[role="status"]')).not.toBeNull()
      expect(document.body.textContent).not.toMatch(/[✓✗]/)
    })

    it('shows the failure the same way, with the cross', async () => {
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockRejectedValue(new Error('boom'))
      render(<App />)
      await clickUnsubscribe()

      const failure = await screen.findByTestId('outcome-failure')
      expect(failure).toHaveAttribute('aria-hidden', 'true')
      const banner = failure.closest('[role="alert"]') as HTMLElement
      expect(banner).toHaveTextContent('We could not unsubscribe you. Please try again.')
      expect(banner).not.toHaveTextContent(/error/i)
      expect(document.body.textContent).not.toMatch(/[✓✗]/)
    })
  })

  describe('the unsubscribe buttons', () => {
    // A page opened from a phone: one clear, full-width primary, red because it ends a subscription
    it('is a large, solid, full-width action on the list confirmation card', async () => {
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(listParams)
      mockURLSearchParams(listParams)
      render(<App />)

      const button = within(await screen.findByTestId('confirm-unsubscribe')).getByRole('button')
      expect(button).toHaveClass('bg-destructive', 'text-white', 'h-10', 'w-full', 'sm:w-auto', 'mt-4')
      expect(button).not.toHaveClass('border-red-500')
      // The list card's accessible name adds the list and starts with the visible word
      expect(button).toHaveAccessibleName('Unsubscribe: Newsletter')
    })

    it('is a large, solid, full-width action on the unsubscribe-from-all card', async () => {
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(noListParams)
      mockURLSearchParams(noListParams)
      render(<App />)

      const button = within(await screen.findByTestId('confirm-unsubscribe-all')).getByRole('button')
      expect(button).toHaveClass('bg-destructive', 'text-white', 'h-10', 'w-full', 'sm:w-auto', 'mt-4')
      expect(button).not.toHaveClass('border-red-500')
    })

    // WCAG 2.5.3: the accessible name must contain the visible label. A fixed aria-label
    // kept saying "Unsubscribe from all marketing emails" while the button read "Processing...".
    it('is named by its visible text while it works', async () => {
      const user = userEvent.setup()
      vi.mocked(notificationCenterApi.parseNotificationCenterParams).mockReturnValue(noListParams)
      mockURLSearchParams(noListParams)
      let finish: (value: { success: boolean }) => void = () => {}
      vi.mocked(notificationCenterApi.unsubscribeOneClick).mockReturnValue(
        new Promise((resolve) => (finish = resolve))
      )
      render(<App />)

      const card = await screen.findByTestId('confirm-unsubscribe-all')
      const button = within(card).getByRole('button')
      expect(button).toHaveAccessibleName('Unsubscribe from all marketing emails')
      expect(button).not.toHaveAttribute('aria-label')

      await user.click(button)
      expect(within(card).getByRole('button')).toHaveAccessibleName('Processing...')
      expect(within(card).getByRole('button')).toHaveTextContent('Processing...')

      finish({ success: true })
      await screen.findByText('You have been unsubscribed from all our marketing emails.')
    })
  })
})

