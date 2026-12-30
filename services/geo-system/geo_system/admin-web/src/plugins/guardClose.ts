// guardClose.ts — 全局防误触(三份同源:portal-web / admin-web / agent-web,改动须三端同步)。
//
// 需求(2026-07-09):
//  ① 所有「取消/关闭」类动作(弹窗右上 X、ESC、默认 footer 取消、遮罩)先弹二次确认,防误触;
//  ② 弹窗打开时点遮罩(黑灰蒙层)不得直接关闭。
//
// 实现:在 app.use(Antd) 之后用 installCloseGuard(app) 覆盖注册 AModal/ADrawer 为守卫包装组件——
//  - maskClosable 默认 false(使用方显式传值可覆盖);
//  - 拦下组件自身发出的关闭意图(Modal 的 cancel / Drawer 的 close,均含 X 与 ESC),先经
//    Modal.confirm 二次确认,确认后才把 update:open(false) 与原 cancel/close 转发给使用方;
//  - 程序化关闭(提交成功后代码置 open=false)不经这些事件,不受影响、不弹确认;
//  - 逃生门::confirm-close="false" 关掉该弹窗的二次确认;:confirm-close-text 自定义提示文案。
//
// 豁免(天然不受影响):Modal.confirm/info 等命令式弹窗与 a-popconfirm 本身就是确认层,
// 不走本包装(否则无限套娃);它们的 maskClosable 默认即 false。
//
// 自定义 footer 里的「取消/关闭」按钮不经组件 cancel 事件,请在点击处调用本文件的 confirmClose()。
import { defineComponent, h, type App, type Component } from 'vue'
import { Drawer, Modal } from 'ant-design-vue'

type Handler = ((...args: unknown[]) => void) | Array<(...args: unknown[]) => void> | undefined

function call(fn: Handler, ...args: unknown[]) {
  if (Array.isArray(fn)) fn.forEach((f) => f(...args))
  else if (typeof fn === 'function') fn(...args)
}

// 同一时刻最多一个「关闭确认」(连点 X 不叠窗)。
let confirming = false

// confirmClose 统一二次确认。自定义「取消/关闭」按钮请用它包住关闭动作:
//   @click="confirmClose(() => (open = false))"
export function confirmClose(onOk: () => void, opts?: { title?: string; content?: string; okText?: string }) {
  if (confirming) return
  confirming = true
  Modal.confirm({
    title: opts?.title || '确认关闭当前窗口?',
    content: opts?.content || '如有未保存的内容,关闭后将丢失。',
    okText: opts?.okText || '确认关闭',
    cancelText: '我再想想',
    // 压过普通弹窗/抽屉(默认 z-index 1000),确认窗永远在最上层
    zIndex: 2100,
    onOk: () => {
      confirming = false
      onOk()
    },
    onCancel: () => {
      confirming = false
    },
  })
}

// makeGuarded 生成守卫包装:拦 closeEvent 与 onUpdate:open 两个关闭出口,二次确认后转发。
function makeGuarded(name: string, base: Component, closeEvent: 'onCancel' | 'onClose') {
  return defineComponent({
    name,
    inheritAttrs: false,
    props: {
      confirmClose: { type: Boolean, default: true },
      confirmCloseText: { type: String, default: '' },
    },
    setup(props, { attrs, slots }) {
      return () => {
        const a = attrs as Record<string, unknown>
        const userClose = a[closeEvent] as Handler
        const userUpdOpen = a['onUpdate:open'] as Handler
        const rest: Record<string, unknown> = {}
        for (const k of Object.keys(a)) {
          if (k !== closeEvent && k !== 'onUpdate:open') rest[k] = a[k]
        }
        const forward = (e?: unknown) => {
          call(userUpdOpen, false)
          call(userClose, e)
        }
        const handleClose = (e?: unknown) => {
          if (!props.confirmClose) {
            forward(e)
            return
          }
          confirmClose(() => forward(e), props.confirmCloseText ? { content: props.confirmCloseText } : undefined)
        }
        return h(base, { maskClosable: false, ...rest, [closeEvent]: handleClose }, slots)
      }
    },
  })
}

// installCloseGuard 在 app.use(Antd) 之后调用:同名覆盖注册(dev 下 Vue 会提示 already registered,
// 属预期——覆盖正是目的;生产 build 无此告警)。
export function installCloseGuard(app: App) {
  app.component('AModal', makeGuarded('AModalGuarded', Modal, 'onCancel'))
  app.component('ADrawer', makeGuarded('ADrawerGuarded', Drawer, 'onClose'))
}
