// Package install 持有安装向导相关的领域常量与服务。
// 阶段 A 仅提供常量；service / handler 在阶段 C 实现。
package install

// InstallLockFile 安装完成后写入的标记文件路径（相对工作目录）。
// 路径同 sale-server 约定。
const InstallLockFile = "configs/install.lock"
