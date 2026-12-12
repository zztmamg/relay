import { Component, type ErrorInfo, type ReactNode } from "react";

// Without this, any error while rendering leaves a blank page with no way out.
export class ErrorBoundary extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {};
  static getDerivedStateFromError(error: Error) {
    return { error };
  }
  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Relay render error", error, info.componentStack);
  }
  render() {
    if (!this.state.error) return this.props.children;
    return (
      <main className="app-crash" role="alert">
        <h1>页面出错了</h1>
        <p>这一页没能显示出来，你的数据没有受影响。可以重新加载；如果反复出现，请把下面这行信息发给所有者。</p>
        <code>{this.state.error.message}</code>
        <div>
          <button type="button" onClick={() => location.reload()}>重新加载</button>
          <button type="button" onClick={() => { location.href = "/"; }}>回到首页</button>
        </div>
      </main>
    );
  }
}
