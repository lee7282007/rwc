import 'dart:async';
import 'package:dio/dio.dart';
import 'package:flutter/material.dart';
import '../services/auth_service.dart';
import '../theme/pb_theme.dart';
import '../widgets/pb_glyph.dart';
import '../widgets/pb_phone.dart';

class LoginScreen extends StatefulWidget {
  final VoidCallback onLoginSuccess;

  const LoginScreen({super.key, required this.onLoginSuccess});

  @override
  State<LoginScreen> createState() => _LoginScreenState();
}

class _LoginScreenState extends State<LoginScreen> {
  final _authService = AuthService();
  final _phoneController = TextEditingController();
  final _codeController = TextEditingController();

  bool _loading = false;
  bool _sendingCode = false;
  String? _error;
  int _countdown = 0;
  Timer? _countdownTimer;

  @override
  void dispose() {
    _phoneController.dispose();
    _codeController.dispose();
    _countdownTimer?.cancel();
    super.dispose();
  }

  Future<void> _sendCode() async {
    final phone = _phoneController.text.trim();
    if (phone.isEmpty) {
      setState(() => _error = '请输入手机号');
      return;
    }
    setState(() {
      _sendingCode = true;
      _error = null;
    });
    try {
      await _authService.sendCode(phone);
      setState(() => _countdown = 60);
      _countdownTimer?.cancel();
      _countdownTimer = Timer.periodic(const Duration(seconds: 1), (t) {
        if (_countdown <= 0) {
          t.cancel();
          return;
        }
        setState(() => _countdown--);
      });
    } on DioException catch (e) {
      final msg = e.response?.data is Map
          ? (e.response!.data as Map)['error']?.toString() ?? '发送失败'
          : '网络错误';
      setState(() => _error = msg);
    } finally {
      if (mounted) setState(() => _sendingCode = false);
    }
  }

  Future<void> _login() async {
    final phone = _phoneController.text.trim();
    final code = _codeController.text.trim();
    if (phone.isEmpty || code.isEmpty) {
      setState(() => _error = '请填写手机号和验证码');
      return;
    }
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      await _authService.loginPhone(phone, code);
      widget.onLoginSuccess();
    } on DioException catch (e) {
      final msg = e.response?.data is Map
          ? (e.response!.data as Map)['error']?.toString() ?? '登录失败'
          : '网络错误';
      setState(() => _error = msg);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    // The phone is dark (design 2026-10-11); the desktop still opens this
    // screen under its light app theme and keeps the original look there.
    final dark = Theme.of(context).brightness == Brightness.dark;
    return Scaffold(
      body: Center(
        child: SingleChildScrollView(
          child: Container(
            constraints: const BoxConstraints(maxWidth: 380),
            padding: const EdgeInsets.all(32),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (dark)
                  Container(
                    width: 72,
                    height: 72,
                    decoration: BoxDecoration(
                      color: PbColors.amber,
                      borderRadius: BorderRadius.circular(24),
                      boxShadow: [
                        BoxShadow(
                          color: PbColors.amber.withValues(alpha: 0.35),
                          blurRadius: 30,
                          offset: const Offset(0, 10),
                        ),
                      ],
                    ),
                    alignment: Alignment.center,
                    child: const PbGlyph(PbGlyphShape.app,
                        size: 38, color: PbColors.onAmber, strokeWidth: 1.9),
                  )
                else
                  const Icon(Icons.photo_library_rounded,
                      size: 64, color: Color(0xFF0071E3)),
                SizedBox(height: dark ? 18 : 12),
                Text('RWC',
                    style: TextStyle(
                        color: dark ? PbColors.text : null,
                        fontSize: dark ? 30 : 28,
                        height: dark ? 38 / 30 : null,
                        fontWeight: FontWeight.w700,
                        letterSpacing: dark ? 0.5 : -0.5)),
                const SizedBox(height: 4),
                Text('个人数据中枢',
                    style: TextStyle(
                        fontSize: 14,
                        color: dark ? PbColors.text2 : Colors.grey[600])),
                const SizedBox(height: 40),
                TextField(
                  controller: _phoneController,
                  keyboardType: TextInputType.phone,
                  decoration:
                      _inputDecoration('手机号', Icons.phone_outlined, dark),
                  onSubmitted: (_) => _sendCode(),
                ),
                const SizedBox(height: 12),
                Row(
                  children: [
                    Expanded(
                      child: TextField(
                        controller: _codeController,
                        keyboardType: TextInputType.number,
                        decoration:
                            _inputDecoration('验证码', Icons.pin_outlined, dark),
                        onSubmitted: (_) => _login(),
                      ),
                    ),
                    const SizedBox(width: 10),
                    SizedBox(
                      height: 52,
                      child: FilledButton.tonal(
                        onPressed:
                            (_countdown > 0 || _sendingCode) ? null : _sendCode,
                        style: dark
                            ? FilledButton.styleFrom(
                                backgroundColor: PbColors.amberTint,
                                foregroundColor: PbColors.amber,
                                disabledBackgroundColor: PbColors.surface2,
                                disabledForegroundColor: PbColors.text2,
                                padding:
                                    const EdgeInsets.symmetric(horizontal: 18),
                                shape: const StadiumBorder(),
                              )
                            : null,
                        child: Text(
                          _countdown > 0 ? '${_countdown}s' : '获取验证码',
                          style: !dark
                              ? const TextStyle(fontSize: 13)
                              : _countdown > 0
                                  ? pbPhoneMono(
                                      size: 13,
                                      color: PbColors.text2,
                                      weight: FontWeight.w600)
                                  : const TextStyle(
                                      fontSize: 13,
                                      fontWeight: FontWeight.w600),
                        ),
                      ),
                    ),
                  ],
                ),
                if (_error != null) ...[
                  const SizedBox(height: 10),
                  Text(_error!,
                      style: TextStyle(
                          color: dark ? PbColors.coral : Colors.redAccent,
                          fontSize: 13),
                      textAlign: TextAlign.center),
                ],
                const SizedBox(height: 20),
                SizedBox(
                  width: double.infinity,
                  height: 50,
                  child: FilledButton(
                    onPressed: _loading ? null : _login,
                    style: dark
                        ? null
                        : FilledButton.styleFrom(
                            backgroundColor: const Color(0xFF0071E3),
                            shape: RoundedRectangleBorder(
                                borderRadius: BorderRadius.circular(12)),
                          ),
                    child: _loading
                        ? SizedBox(
                            width: 20,
                            height: 20,
                            child: CircularProgressIndicator(
                                strokeWidth: 2,
                                color: dark ? PbColors.text2 : Colors.white))
                        : const Text('登录',
                            style: TextStyle(
                                fontSize: 16, fontWeight: FontWeight.w600)),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  InputDecoration _inputDecoration(String label, IconData icon, bool dark) {
    if (dark) {
      // The phone theme's field: surface fill, hairline edge, amber focus.
      return InputDecoration(
        labelText: label,
        prefixIcon: Icon(icon, size: 20),
        contentPadding:
            const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
      );
    }
    return InputDecoration(
      labelText: label,
      prefixIcon: Icon(icon, size: 20),
      filled: true,
      fillColor: Colors.grey[100],
      border: OutlineInputBorder(
          borderRadius: BorderRadius.circular(12), borderSide: BorderSide.none),
      focusedBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(12),
          borderSide: const BorderSide(color: Color(0xFF0071E3), width: 1.5)),
      contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
    );
  }
}
