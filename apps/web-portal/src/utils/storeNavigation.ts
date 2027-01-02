type Store = { lat?: number | string | null; lng?: number | string | null; name?: string; address?: string }

export function hasStoreCoordinates(store?: Store | null): boolean {
  return !!store && store.lat !== null && store.lng !== null && store.lat !== undefined && store.lng !== undefined
    && String(store.lat).trim() !== '' && String(store.lng).trim() !== ''
    && Number.isFinite(Number(store.lat)) && Number.isFinite(Number(store.lng))
    && Math.abs(Number(store.lat)) <= 90 && Math.abs(Number(store.lng)) <= 180
}

// Merchant suggestions and wx.openLocation use GCJ-02 coordinates.
export function storeMapLinks(store?: Store | null) {
  if (!hasStoreCoordinates(store)) return []
  const { lat, lng, name = '门店', address = '' } = store!
  const url = (base: string, params: Record<string, string>) => `${base}?${new URLSearchParams(params)}`
  return [
    { name: '高德地图', url: url('https://uri.amap.com/navigation', { to: `${lng},${lat},${name}`, mode: 'car', coordinate: 'gaode', src: '企来客', callnative: '1' }) },
    { name: '腾讯地图', url: url('https://apis.map.qq.com/uri/v1/marker', { marker: `coord:${lat},${lng};title:${name};addr:${address}`, referer: '企来客' }) },
    { name: '百度地图', url: url('https://api.map.baidu.com/marker', { location: `${lat},${lng}`, title: name, content: address || name, output: 'html', coord_type: 'gcj02', src: '企来客' }) },
  ]
}
