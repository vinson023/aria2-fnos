//go:build unix

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// directoryOwner 从文件信息里取出属主，非 root 运行时用于让新建目录跟随上级目录。
func directoryOwner(info os.FileInfo) (int, int, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, false
	}
	return int(stat.Uid), int(stat.Gid), true
}

func chownDirectory(path string, uid, gid int) error {
	return os.Chown(path, uid, gid)
}

// writableAsUser 以专属应用用户的身份在目录内创建并删除一个临时文件。
// 优先用 setpriv --init-groups：飞牛的访问权常常来自附加组（trimacl），只切换主组
// 会得到假阴性。setpriv 不可用时退回直接设置 Credential。
func writableAsUser(dir string, uid, gid int) error {
	name := filepath.Join(dir, fmt.Sprintf(".aria2-write-test-%d", time.Now().UnixNano()))
	command := exec.Command("setpriv",
		fmt.Sprintf("--reuid=%d", uid), fmt.Sprintf("--regid=%d", gid), "--init-groups",
		"touch", "--", name)
	if _, err := exec.LookPath("setpriv"); err != nil {
		command = exec.Command("touch", "--", name)
		command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	}
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v %s", err, strings.TrimSpace(string(output)))
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("测试文件无法清理: %v", err)
	}
	return nil
}

// adoptDirectoryPermission 确保 other 位可写，返回是否实际发生了改动。
//
// 授权通道的选择来自实机对照实验（飞牛 fnOS，整机重启前后同一目录）：
//
//	775 admin:aria2          -> 705 admin:Administrators   组位被清零，授权失效
//	707 admin:aria2          -> 707 admin:Administrators   组位本就是 0，权限位未变
//	700 aria2:aria2（专属区） -> 完全未被处理
//
// 系统重置共享目录权限时只做「chgrp Administrators + 清空 group 位」，
// owner 与 other 位原样保留。因此任何依赖 group 的授权（chgrp 到专属组并补组写权限）
// 都会在开机后被抹掉，只有 other 位是稳定通道；把目录属主改成应用用户也会被一并改回。
//
// 判定必须看 other 位本身，不能看「当前能否写入」：group 授权仍然有效的目录（例如
// 770 admin:aria2）当前可写，但开机后 group 位归零就会失效。
//
// 代价：other 可写意味着本机任意账号可写该目录。共享文件夹本身就是多用户写入场景，
// SMB 侧仍有 trim_perms 控制，因此实际暴露面与用户原本给共享文件夹的「可读写」一致；
// 相比给 aria2c 增加 cap_dac_override（可覆盖任意文件）仍是更收敛的选择。
func adoptDirectoryPermission(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s 不是目录", path)
	}
	want := info.Mode().Perm() | 0o007
	if want == info.Mode().Perm() {
		return false, nil
	}
	// 只补 other 的 rwx，owner 与 group 位保持用户原有设定。
	if err := os.Chmod(path, want); err != nil {
		return false, err
	}
	return true, nil
}
