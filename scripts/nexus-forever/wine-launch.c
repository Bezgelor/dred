// Wine normally prepends argv[0]. WildStar requires /auth as the first token.
// The helper runs this from the selected Client64 directory.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>

int main(void) {
    WCHAR client[32768];
    DWORD len = GetFullPathNameW(L".\\WildStar64.exe", 32768, client, NULL);
    if (!len || len >= 32768) return 1;
    WCHAR args[] = L"/auth 127.0.0.1 /authNc 127.0.0.1 /lang en /patcher 127.0.0.1 "
                   L"/SettingsKey WildStar /realmDataCenterId 9";
    STARTUPINFOW startup = {0};
    PROCESS_INFORMATION child = {0};
    startup.cb = sizeof(startup);
    if (!CreateProcessW(client, args, NULL, NULL, FALSE, 0, NULL, NULL, &startup, &child))
        return 2;
    CloseHandle(child.hThread);
    WaitForSingleObject(child.hProcess, INFINITE);
    CloseHandle(child.hProcess);
    return 0;
}
