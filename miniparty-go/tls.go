package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

// ListenTLS 在 port 上起 TLS 监听。
// certFile/keyFile 为空时自动生成自签证书并缓存——对应 copyparty cert.py 的行为：
// 自签 + 缓存复用，浏览器锁标跨重启稳定，零配置即可上 https。
// 返回监听器与证书来源描述（供启动横幅显示）。
func ListenTLS(port int, certFile, keyFile, cacheDir string) (net.Listener, string, error) {
	if certFile == "" {
		var err error
		certFile, keyFile, cacheDir, err = ensureSelfSigned(cacheDir)
		if err != nil {
			return nil, "", err
		}
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, "", fmt.Errorf("加载证书失败: %w", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, "", err
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	return tlsLn, certFile, nil
}

// ensureSelfSigned 生成自签证书（ECDSA P-256，有效期 10 年），
// SAN 覆盖 localhost/主机名/所有网卡 IP；缓存于 cacheDir（默认 ~/.cache/miniparty）。
// 已有可用缓存时直接复用——这正是"缓存"的意义：重启后浏览器不会重新报不安全。
func ensureSelfSigned(cacheDir string) (certP, keyP, dir string, err error) {
	if cacheDir == "" {
		base, e := os.UserCacheDir()
		if e != nil {
			return "", "", "", e
		}
		cacheDir = filepath.Join(base, "miniparty")
	}
	dir = cacheDir
	certP = filepath.Join(cacheDir, "cert.pem")
	keyP = filepath.Join(cacheDir, "key.pem")

	if _, e := tls.LoadX509KeyPair(certP, keyP); e == nil {
		return certP, keyP, dir, nil // 缓存命中
	}
	if e := os.MkdirAll(cacheDir, 0o700); e != nil {
		return "", "", "", e
	}

	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return "", "", "", e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return "", "", "", e
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "miniparty", Organization: []string{"miniparty self-signed"}},
		NotBefore:             time.Now().Add(-24 * time.Hour), // 容忍客户端时钟略快
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		BasicConstraintsValid: true,
	}
	if h, e := os.Hostname(); e == nil {
		tmpl.DNSNames = append(tmpl.DNSNames, h)
	}
	if addrs, e := net.InterfaceAddrs(); e == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To16() != nil {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}

	der, e := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if e != nil {
		return "", "", "", e
	}
	keyDER, e := x509.MarshalECPrivateKey(key)
	if e != nil {
		return "", "", "", e
	}

	if e := os.WriteFile(certP, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); e != nil {
		return "", "", "", e
	}
	if e := os.WriteFile(keyP, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); e != nil {
		return "", "", "", e
	}
	return certP, keyP, dir, nil
}
