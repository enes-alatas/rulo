import React from 'react'
import ReactDOM from 'react-dom/client'
import { createBrowserRouter, Navigate, RouterProvider } from 'react-router'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import App from './App'
import { AdminOnly, Session } from './components/Session'
import { needsLogin } from './session'
import Home from './pages/Home'
import ChannelChatPage from './pages/ChannelChatPage'
import LoopDetail from './pages/LoopDetail'
import NewLoop from './pages/NewLoop'
import Activity from './pages/Activity'
import Channels from './pages/Channels'
import Connections from './pages/Connections'
import Settings from './pages/Settings'
import Rules from './pages/Rules'
import SignInApproval from './pages/SignInApproval'
import EgressRequestPage from './pages/EgressRequestPage'
import './styles.css'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      refetchInterval: 15000,
      staleTime: 3000,
      // A refused session is not a flaky request: retrying it three times
      // with backoff only delays the login page by the length of the
      // backoff, and does it once per query on the screen (#239).
      retry: (failureCount, error) => !needsLogin(error) && failureCount < 3,
    },
  },
})

const router = createBrowserRouter([
  // An agent's sign-in lands here (#1947): a page of its own, outside the
  // room's chrome, behind the same session gate, so a browser that isn't
  // signed in signs in and comes back to the approval.
  { path: '/oauth/authorize', element: <SignInApproval /> },
  // The link a loop sends for an egress host it asks for (#2045), the same
  // way: a page of its own, reached from chat, often on a phone.
  { path: '/egress-requests/:id', element: <EgressRequestPage /> },
  {
    path: '/',
    element: <App />,
    children: [
      { index: true, element: <Home /> },
      { path: 'loops/:name', element: <LoopDetail /> },
      {
        path: 'new',
        element: (
          <AdminOnly>
            <NewLoop />
          </AdminOnly>
        ),
      },
      { path: 'activity', element: <Activity /> },
      // Undelivered was a page of its own until it became a pane of each loop
      // (#281). A saved link lands on Fleet, where every loop with a failure
      // carries the badge that opens its pane, rather than on a router error.
      { path: 'undelivered', element: <Navigate to="/" replace /> },
      // Access was a page of its own until a link became the gate (#732): who
      // reaches the loops is now Settings → Users and access.
      { path: 'access', element: <Navigate to="/settings" replace /> },
      { path: 'channels', element: <Channels /> },
      { path: 'channels/:name', element: <ChannelChatPage /> },
      { path: 'connections', element: <Connections /> },
      { path: 'settings', element: <Settings /> },
      { path: 'rules', element: <Rules /> },
    ],
  },
])

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <QueryClientProvider client={queryClient}>
      <Session>
        <RouterProvider router={router} />
      </Session>
    </QueryClientProvider>
  </React.StrictMode>,
)
