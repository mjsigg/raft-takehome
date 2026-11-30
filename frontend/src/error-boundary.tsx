import { Component, type ErrorInfo, type ReactNode } from 'react';

type Props = {
  scope: string;
  onReset?: () => void;
  children: ReactNode;
};

type State = {
  error: Error | null;
  componentStack: string;
};

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null, componentStack: '' };

  static getDerivedStateFromError(error: Error): Partial<State> {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    this.setState({ componentStack: info.componentStack ?? '' });
    console.error(`[ErrorBoundary:${this.props.scope}]`, error, info.componentStack);
  }

  render() {
    if (!this.state.error) return this.props.children;

    return (
      <section className="error-boundary" role="alert">
        <h3>Uncaught UI error in {this.props.scope}</h3>
        <p className="error-boundary-msg">{this.state.error.message || String(this.state.error)}</p>
        {this.state.componentStack && (
          <details open>
            <summary>Component stack</summary>
            <pre>{this.state.componentStack.trim()}</pre>
          </details>
        )}
        <button
          type="button"
          onClick={() => {
            this.setState({ error: null, componentStack: '' });
            this.props.onReset?.();
          }}
        >
          {this.props.onReset ? 'Close & recover' : 'Reload view'}
        </button>
      </section>
    );
  }
}
