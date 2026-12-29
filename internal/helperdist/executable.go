package helperdist

import (
	"encoding/binary"
	"errors"
	"io"
)

// Mach-O constants from Apple XNU:
// EXTERNAL_HEADERS/mach-o/loader.h (MH_MAGIC_64, MH_EXECUTE, mach_header_64)
// osfmk/mach/machine.h (CPU_TYPE_X86_64, CPU_TYPE_ARM64)
const (
	machoMagic64       = 0xfeedfacf
	machoFileExecute   = 2
	machoCPUTypeX86_64 = 0x01000007
	machoCPUTypeARM64  = 0x0100000c
	machoHeaderSize    = 32
)

// PE constants from Microsoft PE/COFF:
// IMAGE_DOS_SIGNATURE, IMAGE_NT_SIGNATURE, IMAGE_FILE_MACHINE_AMD64,
// IMAGE_FILE_MACHINE_ARM64, IMAGE_FILE_EXECUTABLE_IMAGE, IMAGE_FILE_DLL.
const (
	peDOSMagic            = 0x5A4D
	peNTSignature         = 0x00004550
	peMachineAMD64        = 0x8664
	peMachineARM64        = 0xaa64
	peFileExecutableImage = 0x0002
	peFileDLL             = 0x2000
	peMaxNTHeaderOffset   = 1024
)

func ValidateAgentELF(reader io.Reader, size int64, arch string) error {
	var prefix [20]byte
	if size < int64(len(prefix)) {
		return errors.New("binary is truncated")
	}
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return errors.New("binary is truncated")
	}
	if string(prefix[0:4]) != "\x7fELF" || prefix[4] != 2 || prefix[5] != 1 {
		return errors.New("binary is not a 64-bit little-endian ELF")
	}
	wantMachine := uint16(62)
	if arch == "arm64" {
		wantMachine = 183
	}
	if binary.LittleEndian.Uint16(prefix[18:20]) != wantMachine {
		return errors.New("binary architecture does not match target")
	}
	if copied, err := io.Copy(io.Discard, reader); err != nil || copied != size-int64(len(prefix)) {
		return errors.New("binary is truncated")
	}
	return nil
}

func ValidateAgentMachO(reader io.Reader, size int64, arch string) error {
	if size < machoHeaderSize {
		return errors.New("binary is truncated")
	}
	var prefix [16]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return errors.New("binary is truncated")
	}
	if binary.LittleEndian.Uint32(prefix[0:4]) != machoMagic64 {
		return errors.New("binary is not a 64-bit Mach-O executable")
	}
	wantCPU := uint32(machoCPUTypeX86_64)
	if arch == "arm64" {
		wantCPU = machoCPUTypeARM64
	}
	if binary.LittleEndian.Uint32(prefix[4:8]) != wantCPU {
		return errors.New("binary architecture does not match target")
	}
	if binary.LittleEndian.Uint32(prefix[12:16]) != machoFileExecute {
		return errors.New("binary is not a 64-bit Mach-O executable")
	}
	if copied, err := io.Copy(io.Discard, reader); err != nil || copied != size-int64(len(prefix)) {
		return errors.New("binary is truncated")
	}
	return nil
}

func ValidateAgentPE(reader io.Reader, size int64, arch string) error {
	if size < 64 {
		return errors.New("binary is truncated")
	}
	prefixLen := int(size)
	if prefixLen > peMaxNTHeaderOffset+24 {
		prefixLen = peMaxNTHeaderOffset + 24
	}
	prefix := make([]byte, prefixLen)
	if _, err := io.ReadFull(reader, prefix); err != nil {
		return errors.New("binary is truncated")
	}
	if binary.LittleEndian.Uint16(prefix[0:2]) != peDOSMagic {
		return errors.New("binary is not a Windows PE executable")
	}
	ntOffset := int(binary.LittleEndian.Uint32(prefix[0x3C:0x40]))
	if ntOffset < 64 || ntOffset > peMaxNTHeaderOffset || ntOffset+24 > len(prefix) || int64(ntOffset)+24 > size {
		return errors.New("binary is not a Windows PE executable")
	}
	if binary.LittleEndian.Uint32(prefix[ntOffset:ntOffset+4]) != peNTSignature {
		return errors.New("binary is not a Windows PE executable")
	}
	wantMachine := uint16(peMachineAMD64)
	if arch == "arm64" {
		wantMachine = peMachineARM64
	}
	if binary.LittleEndian.Uint16(prefix[ntOffset+4:ntOffset+6]) != wantMachine {
		return errors.New("binary architecture does not match target")
	}
	characteristics := binary.LittleEndian.Uint16(prefix[ntOffset+22 : ntOffset+24])
	if characteristics&peFileExecutableImage == 0 || characteristics&peFileDLL != 0 {
		return errors.New("binary is not a Windows PE executable")
	}
	if copied, err := io.Copy(io.Discard, reader); err != nil || copied != size-int64(len(prefix)) {
		return errors.New("binary is truncated")
	}
	return nil
}
