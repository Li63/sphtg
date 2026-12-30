import axios from 'axios'
export const api=axios.create({baseURL:'/api/v1',withCredentials:true,timeout:30000})
api.interceptors.response.use(r=>r,e=>Promise.reject(new Error(e.response?.data?.detail||e.message||'请求失败')))
