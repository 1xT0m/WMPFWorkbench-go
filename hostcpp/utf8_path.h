#pragma once

#include <windows.h>
#include <cstdio>
#include <string>

static inline std::wstring Utf8ToWide(const std::string& value) {
    if (value.empty()) return std::wstring();
    int needed = MultiByteToWideChar(CP_UTF8, 0, value.data(), static_cast<int>(value.size()), nullptr, 0);
    if (needed <= 0) return std::wstring();
    std::wstring out(static_cast<size_t>(needed), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, value.data(), static_cast<int>(value.size()), out.data(), needed);
    return out;
}

static inline std::string WideToUtf8(const std::wstring& value) {
    if (value.empty()) return std::string();
    int needed = WideCharToMultiByte(CP_UTF8, 0, value.data(), static_cast<int>(value.size()), nullptr, 0, nullptr, nullptr);
    if (needed <= 0) return std::string();
    std::string out(static_cast<size_t>(needed), '\0');
    WideCharToMultiByte(CP_UTF8, 0, value.data(), static_cast<int>(value.size()), out.data(), needed, nullptr, nullptr);
    return out;
}

// Read environment variables directly from the OS UTF-16 block so path values
// stay true UTF-8 even when the host system ANSI code page is CP936 (GBK).
static inline std::string GetEnvUtf8(const wchar_t* name) {
    if (!name || !*name) return std::string();
    DWORD needed = GetEnvironmentVariableW(name, nullptr, 0);
    if (needed == 0) return std::string();
    std::wstring buf(static_cast<size_t>(needed), L'\0');
    DWORD written = GetEnvironmentVariableW(name, buf.data(), needed);
    if (written == 0 || written >= needed) return std::string();
    buf.resize(static_cast<size_t>(written));
    return WideToUtf8(buf);
}

static inline std::string ReadTextUtf8Path(const std::string& pathUtf8) {
    std::wstring pathW = Utf8ToWide(pathUtf8);
    if (pathW.empty()) return std::string();
    FILE* f = nullptr;
    if (_wfopen_s(&f, pathW.c_str(), L"rb") != 0 || !f) return std::string();
    std::string s;
    char buf[8192];
    size_t n;
    while ((n = fread(buf, 1, sizeof(buf), f)) > 0) s.append(buf, n);
    fclose(f);
    while (!s.empty() && (s.back() == '\n' || s.back() == '\r')) s.pop_back();
    return s;
}
