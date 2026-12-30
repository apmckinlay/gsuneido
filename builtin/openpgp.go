// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/util/openpgputil"
	"github.com/apmckinlay/gsuneido/util/system"

	"github.com/ProtonMail/go-crypto/openpgp"
)

type suOpenPGP struct {
	staticClass[suOpenPGP]
}

func init() {
	Global.Builtin("OpenPGP", &suOpenPGP{})
}

func (*suOpenPGP) String() string {
	return "OpenPGP /* builtin class */"
}

func (pgp *suOpenPGP) Equal(other any) bool {
	return pgp == other
}

func (*suOpenPGP) Lookup(_ *Thread, method string) Value {
	return openpgpMethods[method]
}

var openpgpMethods = methods("opgp")

var _ = staticMethod(opgp_SymmetricEncrypt,
	"(passphrase :string, source :string, toFile = false) :string|void")

func opgp_SymmetricEncrypt(th *Thread, args []Value) Value {
	passphrase, source, toFile := args[0], args[1], args[2]
	if toFile == False {
		return opgpStr(passphrase, source, symEncrypt)
	}
	return opgpFile(th, passphrase, source, toFile, symEncrypt)
}

var _ = staticMethod(opgp_SymmetricDecrypt,
	"(passphrase :string, source :string, toFile = false) :string|void")

func opgp_SymmetricDecrypt(th *Thread, args []Value) Value {
	passphrase, source, toFile := args[0], args[1], args[2]
	if toFile == False {
		return opgpStr(passphrase, source, symDecrypt)
	}
	return opgpFile(th, passphrase, source, toFile, symDecrypt)
}

var _ = staticMethod(opgp_PublicEncrypt,
	"(publicKey :string, source :string, toFile = false) :string|void")

func opgp_PublicEncrypt(th *Thread, args []Value) Value {
	publicKey, source, toFile := args[0], args[1], args[2]
	if toFile == False {
		return opgpStr(ToStr(publicKey), source, asymEncrypt)
	}
	return opgpFile(th, ToStr(publicKey), source, toFile, asymEncrypt)
}

var _ = staticMethod(opgp_PrivateDecrypt,
	"(privateKey :string, passphrase :string, source :string, toFile = false) :string|void")

func opgp_PrivateDecrypt(th *Thread, args []Value) Value {
	kp := keyPair{privateKey: ToStr(args[0]), passphrase: ToStr(args[1])}
	source, toFile := args[2], args[3]
	if toFile == False {
		return opgpStr(kp, source, asymDecrypt)
	}
	return opgpFile(th, kp, source, toFile, asymDecrypt)
}

type keyPair struct {
	privateKey string
	passphrase string
}

var _ = staticMethod(opgp_KeyGen, "(name :string, email :string, passphrase :string) :object")

func opgp_KeyGen(name, email, passphrase Value) Value {
	const rsaBits = 2048
	publicKey, privateKey, err := openpgputil.GenerateArmoredKeyPair(
		ToStr(name), ToStr(email), ToStr(passphrase), rsaBits)
	ck(err)

	ob := &SuObject{}
	ob.Set(StrVal("public"), StrVal(publicKey))
	ob.Set(StrVal("private"), StrVal(privateKey))
	return ob
}

var _ = staticMethod(opgp_KeyId, "(key :string) :string")

func opgp_KeyId(key Value) Value {
	entity, err := openpgputil.ReadArmoredEntity(ToStr(key))
	ck(err)
	return StrVal(openpgputil.KeyIDHex(entity))
}

var _ = staticMethod(opgp_KeyEntity, "(key :string) :false|string")

func opgp_KeyEntity(key Value) Value {
	entity, err := openpgputil.ReadArmoredEntity(ToStr(key))
	ck(err)
	if name := openpgputil.FirstIdentity(entity); name != "" {
		return StrVal(name)
	}
	return False
}

var _ = staticMethod(opgp_Members, "() :object")

func opgp_Members() Value {
	return methodList(openpgpMethods)
}

//-------------------------------------------------------------------

type encdec[T any] func(passphrase T, src io.Reader, dst io.Writer)

func opgpStr[T any](key T, source Value, f encdec[T]) Value {
	src := strings.NewReader(ToStr(source))
	dst := new(bytes.Buffer)
	f(key, src, dst)
	return StrVal(dst.String())
}

func opgpFile[T any](th *Thread, key T, fromFile, toFile Value,
	f encdec[T]) Value {
	from := ToStr(fromFile)
	to := ToStr(toFile)
	if sandboxed(th) {
		fromPath, err := sandboxPath(th, "OpenPGP", from)
		if err != nil {
			panic(err.Error())
		}
		toPath, err := sandboxPath(th, "OpenPGP", to)
		if err != nil {
			panic(err.Error())
		}
		from = fromPath
		to = toPath
	}
	src, err := os.Open(from)
	ck(err)
	defer src.Close()
	dst, err := os.CreateTemp(filepath.Dir(to), "su")
	ck(err)
	defer os.Remove(dst.Name())
	defer dst.Close()
	f(key, src, dst)
	ck(dst.Close())
	ck(system.RenameBak(dst.Name(), to))
	return nil
}

func symEncrypt(passphrase Value, src io.Reader, dst io.Writer) {
	encrypter, err := openpgp.SymmetricallyEncrypt(
		dst, []byte(ToStr(passphrase)), nil, nil)
	ck(err)
	_, err = io.Copy(encrypter, src)
	ck(err)
	ck(encrypter.Close()) // writes the final data
}

func symDecrypt(passphrase Value, src io.Reader, dst io.Writer) {
	first := true
	prompt := func(keys []openpgp.Key, symmetric bool) ([]byte, error) {
		if first {
			first = false
			return []byte(ToStr(passphrase)), nil
		}
		return nil, errors.New("Symmetric Decrypt: invalid passphrase")
	}
	md, err := openpgp.ReadMessage(src, nil, prompt, nil)
	ck(err)
	_, err = io.Copy(dst, md.UnverifiedBody)
	ck(err)
}

func asymEncrypt(publicKey string, src io.Reader, dst io.Writer) {
	publicKeyRing, err := openpgputil.ReadArmoredKeyRing(publicKey)
	ck(err)
	encryptor, err := openpgputil.Encrypt(dst, publicKeyRing)
	ck(err)
	_, err = io.Copy(encryptor, src)
	ck(err)
	ck(encryptor.Close()) // writes the final data
}

func asymDecrypt(kp keyPair, src io.Reader, dst io.Writer) {
	privateKeyRing, err := openpgputil.ReadPrivateKeyRing(
		kp.privateKey, kp.passphrase)
	ck(err)
	md, err := openpgp.ReadMessage(src, privateKeyRing, nil, openpgputil.Config())
	ck(err)
	_, err = io.Copy(dst, md.UnverifiedBody)
	ck(err)
}

func ck(err error) {
	if err != nil {
		panic("OpenPGP: " + strings.Replace(err.Error(), "openpgp: ", "", 1))
	}
}
