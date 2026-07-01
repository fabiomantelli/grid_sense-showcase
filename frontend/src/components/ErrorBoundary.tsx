import { Component, type ReactNode } from 'react'

interface Props { children: ReactNode }
interface State { error: Error | null }

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: Error): State {
    return { error }
  }

  componentDidCatch(error: Error, info: { componentStack: string }) {
    console.error('[ErrorBoundary] Component:', info.componentStack)
    console.error('[ErrorBoundary] Error:', error)
  }

  render() {
    if (this.state.error) {
      return (
        <div style={{
          padding: 24, background: '#7f1d1d', color: '#fca5a5',
          fontFamily: 'monospace', fontSize: 13, borderRadius: 6, margin: 16,
        }}>
          <strong>Render Error</strong>
          <pre style={{ marginTop: 8, whiteSpace: 'pre-wrap', fontSize: 11 }}>
            {this.state.error.message}
          </pre>
          <button
            onClick={() => this.setState({ error: null })}
            style={{ marginTop: 12, padding: '4px 12px', background: '#ef4444', color: '#fff', border: 'none', borderRadius: 4, cursor: 'pointer' }}
          >
            Retry
          </button>
        </div>
      )
    }
    return this.props.children
  }
}
