#include <windows.h>
#include <cassert>
#include <cstdio>
#include <string>
#include "utf8_path.h"

int main() {
    const std::wstring sampleW = L"E:\\\u4e2d\u6587\u8def\u5f84\\\u65e5\u672c\u8a9e \u30c6\u30b9\u30c8\\WMPF\u5de5\u4f5c\u53f0";
    const std::string sampleUtf8 = WideToUtf8(sampleW);
    assert(!sampleUtf8.empty());
    assert(Utf8ToWide(sampleUtf8) == sampleW);

    const wchar_t* envName = L"WMPF_TEST_UTF8_PATH";
    assert(SetEnvironmentVariableW(envName, sampleW.c_str()) != FALSE);
    const std::string fromEnv = GetEnvUtf8(envName);
    assert(fromEnv == sampleUtf8);
    assert(Utf8ToWide(fromEnv) == sampleW);
    SetEnvironmentVariableW(envName, nullptr);
    assert(GetEnvUtf8(envName).empty());

    wchar_t tempDir[MAX_PATH] = {};
    DWORD n = GetTempPathW(MAX_PATH, tempDir);
    assert(n > 0 && n < MAX_PATH);
    std::wstring dirW = std::wstring(tempDir, n) + L"wmpf_utf8_\u4e2d\u6587 \u65e5\u672c\u8a9e";
    CreateDirectoryW(dirW.c_str(), nullptr);
    std::wstring fileW = dirW + L"\\login_\u6d4b\u8bd5.txt";

    FILE* f = nullptr;
    assert(_wfopen_s(&f, fileW.c_str(), L"wb") == 0 && f != nullptr);
    const char* payload = "token=ok-utf8\r\n";
    fwrite(payload, 1, strlen(payload), f);
    fclose(f);

    const std::string readBack = ReadTextUtf8Path(WideToUtf8(fileW));
    assert(readBack == "token=ok-utf8");

    DeleteFileW(fileW.c_str());
    RemoveDirectoryW(dirW.c_str());
    return 0;
}
