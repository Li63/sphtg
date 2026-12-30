/* cmap.js — 「联系方式 + 地图」区块的 OpenStreetMap(Leaflet)初始化脚本。
 *
 * 自托管(与 widget.js / ghs.png 同理):避免外链 CDN 被墙/变慢导致地图加载失败。
 * 经 /cmap.js 路由对外暴露;leaflet.js / leaflet.css 由本脚本按需注入(同样自托管路由)。
 *
 * 契约:扫描页面里所有 .g-cmap__leaflet[data-lat][data-lng][data-zoom][data-label],
 *       渲染一张带标记的交互地图。坐标系 = WGS84(GPS 原始坐标),
 *       请勿直接填高德(GCJ-02)/百度(BD-09)坐标,否则会偏移数百米。
 *
 * 幂等:多个地图区块共存时只加载一次 Leaflet;脚本被多次执行也安全(data-cmap-inited 守卫)。
 */
(function () {
  'use strict';

  function initOne(el) {
    var lat = parseFloat(el.getAttribute('data-lat'));
    var lng = parseFloat(el.getAttribute('data-lng'));
    if (isNaN(lat) || isNaN(lng)) return; // 坐标非法 → 跳过(模板已尽量不渲染该容器)
    var zoom = parseInt(el.getAttribute('data-zoom'), 10);
    if (isNaN(zoom) || zoom < 1 || zoom > 19) zoom = 15;
    el.setAttribute('data-cmap-inited', '1'); // 先占位,防同一容器重复 init 报错

    var map = L.map(el, { scrollWheelZoom: false }).setView([lat, lng], zoom);
    L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
      maxZoom: 19,
      // OSM 使用政策硬要求:必须保留版权署名,勿移除。
      attribution: '&copy; OpenStreetMap contributors'
    }).addTo(map);

    // 用内联 SVG 的 divIcon 当标记 → 不依赖 Leaflet 默认 marker 图片(免去自托管 PNG、永不裂图)。
    var icon = L.divIcon({
      className: 'g-cmap__pin',
      html: '<svg width="28" height="40" viewBox="0 0 28 40" xmlns="http://www.w3.org/2000/svg">' +
            '<path d="M14 0C6.3 0 0 6.3 0 14c0 9.6 14 26 14 26s14-16.4 14-26C28 6.3 21.7 0 14 0z" fill="#e23b3b"/>' +
            '<circle cx="14" cy="14" r="5.2" fill="#ffffff"/></svg>',
      iconSize: [28, 40],
      iconAnchor: [14, 40],
      popupAnchor: [0, -36]
    });
    var marker = L.marker([lat, lng], { icon: icon }).addTo(map);
    var label = el.getAttribute('data-label') || '';
    if (label) marker.bindPopup(label);

    // 容器可能在隐藏/动画后才定尺寸,补一次 invalidateSize 防灰块。
    setTimeout(function () { map.invalidateSize(); }, 200);
  }

  function initAll() {
    var nodes = document.querySelectorAll('.g-cmap__leaflet:not([data-cmap-inited])');
    for (var i = 0; i < nodes.length; i++) initOne(nodes[i]);
  }

  // 按需加载 Leaflet,加载中的并发调用排进回调队列,加载完成后一次性触发。
  function ensureLeaflet(cb) {
    if (window.L) { cb(); return; }
    if (window.__leafletReady) { window.__leafletReady.push(cb); return; }
    window.__leafletReady = [cb];

    var css = document.createElement('link');
    css.rel = 'stylesheet';
    css.href = '/leaflet.css';
    document.head.appendChild(css);

    var s = document.createElement('script');
    s.src = '/leaflet.js';
    s.onload = function () {
      var queue = window.__leafletReady || [];
      window.__leafletReady = null;
      for (var i = 0; i < queue.length; i++) {
        try { queue[i](); } catch (e) { /* 单个区块失败不影响其它 */ }
      }
    };
    document.head.appendChild(s);
  }

  function boot() {
    if (!document.querySelector('.g-cmap__leaflet:not([data-cmap-inited])')) return;
    ensureLeaflet(initAll);
  }

  if (document.readyState !== 'loading') boot();
  else document.addEventListener('DOMContentLoaded', boot);
})();
