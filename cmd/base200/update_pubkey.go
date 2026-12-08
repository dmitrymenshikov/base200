package main

// updatePubKeyPEM is the release signing public key. The matching private key
// is kept offline by the maintainer; every published SHA256SUMS is signed with
// it (RSA-4096 / PKCS#1 v1.5 over SHA-256). Keeping the key in the binary makes
// verification independent of the mirror that serves the artifacts.
const updatePubKeyPEM = `-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEA87kLdUbel5k29WGXMwE8
PmjlKkus0QEGvOPrHtjSf1ZQNONNYkr+dPkGl8bken9RuTDFm8jYyqS5vkCyBetQ
3ZyynMjoKxNjT3QKfkZubFPKJzvfPP5u6o/i/1ZjC+D2R1uIp4jwWGeb9iGohZZM
Iwd8Y/to2+wbIxbEj9Vf5r5LwhnuohLjvVYRf2EWDdpSo1e+I0lWRrMzvuwvrYyU
9RZnswtVFeQTShGMUatBsQ00oGiam/rl2IOE1aDR2RNzB5dS4y8aQPoISG0psFXi
wlP3JehPh37vPbfWFCXL+G++yFx/IH6pd7lejRtPJibrfD3Yfu3Xx7ChC/MzbJbt
Ruc6S6tYmzIWxXj9NZpMZZEBSzArvsMPPcOB8mIHdI4CLdiQ6yQXHyDHocwgyb/W
A3izymrugeS2lNGDfolCTPg7qsewDglT63eI+L/lKebSOy6n0VR4esv1MdjZ2eTG
DVkC2wTLyrKNlhMG57MhkHsKJBGNAFnZOe6DrMzeIdRm93xujAXCKU61bOjassQk
CEnJsl1l0E2COO745Msrr44l01ovKpnLRrqMFl0CN2nio8Yziau4kre5niFZxwl3
8RJzJiI446jX0FLlLqxAtzfIrq/cz4kNXQs9f2YbFyTCGAL3psFK9jcXEX427FGh
Ria7ftmRWkTCxrgVVgIhl1cCAwEAAQ==
-----END PUBLIC KEY-----
`
