import { defineConfig, mergeConfig, type ProxyOptions } from 'vite';
import baseConfig from './vite.config';

const host = '127.0.0.1';
const port = 5173;
const devOrigin = 'http://127.0.0.1:5173';
const clientPort = Number(process.env.ENGRAM_CLIENT_PORT);
if (!Number.isInteger(clientPort) || clientPort < 1024 || clientPort > 65535 || clientPort === port) {
  throw new Error('Set ENGRAM_CLIENT_PORT to the running Engram client’s loopback port.');
}
const target = 'http://127.0.0.1:' + clientPort;

const clientProxy: ProxyOptions = {
  target,
  changeOrigin: true,
  configure(proxy) {
    proxy.on('proxyReq', (outgoing, request) => {
      // Keep the client's origin check for callers outside this Vite instance.
      if (request.headers.origin === devOrigin) outgoing.setHeader('Origin', target);
    });
    proxy.on('proxyRes', (response) => {
      // The browser loads the same sandboxed frame through Vite's loopback port.
      const policy = response.headers['content-security-policy'];
      if (typeof policy === 'string') {
        response.headers['content-security-policy'] = policy.replaceAll(target, devOrigin);
      }
    });
  },
};

export default mergeConfig(baseConfig, defineConfig({
  plugins: [{
    name: 'engram-client-development',
    apply: 'serve',
    transformIndexHtml() {
      return [{
        tag: 'script',
        children: 'window.__ENGRAM_DESKTOP__ = true;',
        injectTo: 'head-prepend',
      }];
    },
  }],
  server: {
    host,
    port,
    cors: false,
    proxy: {
      '^/(?:api|assets|static|card-frame|edit-frame|fm)/': clientProxy,
      '^/media(?:/|$)': {
        ...clientProxy,
        bypass(request) {
          if (request.method === 'GET' && request.url?.split('?')[0] === '/media') return '/index.html';
        },
      },
      '^/decks/[^/]+/(?:media|package)(?:[?]|$)': clientProxy,
      '^/(?:healthz|favicon[.]ico)(?:[?]|$)': clientProxy,
    },
  },
}));
