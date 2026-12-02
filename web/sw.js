const CACHE_NAME = 'quyenanh-v132';
const STATIC_ASSETS = [
  '/',
  '/index.html',
  '/style.css?v=132',
  '/liquid-glass.css?v=132',
  '/app.js?v=132',
  '/assets/imperial-tiger-bg-dark.jpg?v=132',
  '/assets/imperial-tiger-bg-2-dark.jpg?v=132',
  '/assets/imperial-tiger-bg-3-dark.jpg?v=132',
  '/assets/imperial-tiger-bg-light.jpg?v=132',
  '/assets/imperial-tiger-bg-2-light.jpg?v=132',
  '/assets/imperial-tiger-bg-3-light.jpg?v=132',
  '/assets/imperial-tiger-crest.jpg?v=132',
  '/manifest.webmanifest',
  '/icons/icon-192.png?v=31',
  '/icons/icon-512.png?v=31'
];

self.addEventListener('install', (event) => {
  self.skipWaiting();
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => cache.addAll(STATIC_ASSETS)).catch(() => { })
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(
        keys.map((key) => {
          if (key !== CACHE_NAME) return caches.delete(key);
        })
      )
    ).then(() => self.clients.claim()).then(() => {
      // Báo hiệu cho toàn bộ client tab đang mở tự reload để nạp giao diện mới nhất ngay lập tức
      return self.clients.matchAll({ type: 'window' }).then((clients) => {
        clients.forEach((client) => {
          client.postMessage({ type: 'FORCE_RELOAD' });
        });
      });
    })
  );
});

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'GET') return;
  const url = new URL(event.request.url);
  if (url.origin !== self.location.origin || url.pathname.startsWith('/api/') || url.pathname.startsWith('/healthz')) {
    return;
  }

  // Tài nguyên tĩnh đã gắn ?v=... hoặc ảnh/icon bất biến: Cache-First để mở app tức thì (< 50ms)
  const isVersionedOrMedia = url.searchParams.has('v') ||
    url.pathname.startsWith('/ali/') ||
    url.pathname.startsWith('/icons/');

  if (isVersionedOrMedia) {
    event.respondWith(
      caches.match(event.request).then((cached) => {
        if (cached) return cached;
        return fetch(event.request).then((resp) => {
          if (resp.status === 200) {
            const clone = resp.clone();
            caches.open(CACHE_NAME).then((cache) => cache.put(event.request, clone));
          }
          return resp;
        });
      })
    );
    return;
  }

  // HTML shell & manifest: Network-First để phát hiện bản ?v= mới ngay khi máy chủ cập nhật
  event.respondWith(
    fetch(event.request).then((resp) => {
      if (resp.status === 200) {
        const clone = resp.clone();
        caches.open(CACHE_NAME).then((cache) => cache.put(event.request, clone));
      }
      return resp;
    }).catch(() => caches.match(event.request).then((cached) => cached || caches.match('/index.html')))
  );
});

// Xử lý thông điệp từ trang
self.addEventListener('message', (event) => {
  if (event.data && event.data.type === 'SKIP_WAITING') {
    self.skipWaiting();
  }
});

// Xử lý Web Push Notification (Tương thích chuẩn Apple APNs iOS 16.4+ & Android)
self.addEventListener('push', (event) => {
  let data = { title: 'Quyền Anh', body: 'Bạn có lời nhắc sức khoẻ mới!', url: '/' };
  try {
    if (event.data) {
      data = Object.assign(data, event.data.json());
    }
  } catch (e) {
    if (event.data) data.body = event.data.text();
  }

  const options = {
    body: data.body || '',
    icon: '/icons/icon-192.png',
    badge: '/icons/icon-192.png',
    data: { url: data.url || '/' }
  };

  event.waitUntil(
    Promise.all([
      self.registration.showNotification(data.title || 'Quyền Anh', options).catch((err) => {
        console.error('showNotification error:', err);
      }),
      self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windowClients) => {
        for (let client of windowClients) {
          client.postMessage({
            type: 'PUSH_RECEIVED',
            title: data.title || 'Quyền Anh',
            body: data.body || ''
          });
        }
      }).catch(() => { })
    ])
  );
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const targetUrl = (event.notification.data && event.notification.data.url) || '/';
  event.waitUntil(
    clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windowClients) => {
      for (let client of windowClients) {
        if (client.url.includes(self.location.origin) && 'focus' in client) {
          client.navigate(targetUrl);
          return client.focus();
        }
      }
      if (clients.openWindow) {
        return clients.openWindow(targetUrl);
      }
    })
  );
});
