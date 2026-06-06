import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../app_providers.dart';
import 'owner_api_client.dart';

class OwnerCockpitScreen extends ConsumerStatefulWidget {
  const OwnerCockpitScreen({super.key});

  @override
  ConsumerState<OwnerCockpitScreen> createState() => _OwnerCockpitScreenState();
}

class _OwnerCockpitScreenState extends ConsumerState<OwnerCockpitScreen> {
  final _emailController = TextEditingController();
  final _passwordController = TextEditingController();
  final _reviewNoteController = TextEditingController();
  final _assigneeController = TextEditingController();

  OwnerDigest _digest = OwnerDigest.empty();
  List<OwnerAlertSummary> _alerts = [];
  OwnerAlertDetail? _selectedAlert;
  String? _selectedOutletId;
  bool _loading = false;
  String? _error;
  String? _message;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _refreshIfSignedIn());
  }

  @override
  void dispose() {
    _emailController.dispose();
    _passwordController.dispose();
    _reviewNoteController.dispose();
    _assigneeController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Owner Cockpit'),
        actions: [
          IconButton(
            tooltip: 'Refresh',
            onPressed: _loading ? null : _refresh,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: SafeArea(
        child: RefreshIndicator(
          onRefresh: _refresh,
          child: ListView(
            padding: const EdgeInsets.all(16),
            children: [
              _OwnerSignInPanel(
                emailController: _emailController,
                passwordController: _passwordController,
                onSignIn: _loading ? null : _signIn,
              ),
              const SizedBox(height: 16),
              if (_message != null) _InfoBanner(message: _message!),
              if (_error != null) _ErrorBanner(message: _error!),
              const SizedBox(height: 8),
              _OutletSwitcher(
                selectedOutletId: _selectedOutletId,
                outletIds: _outletIds,
                onChanged: (outletId) {
                  setState(() => _selectedOutletId = outletId);
                  _refresh();
                },
              ),
              const SizedBox(height: 16),
              _DigestPanel(digest: _digest),
              const SizedBox(height: 16),
              LayoutBuilder(
                builder: (context, constraints) {
                  final feed = _AlertFeed(
                    alerts: _alerts,
                    selectedAlertId: _selectedAlert?.summary.id,
                    onOpen: _loading ? null : _openAlert,
                  );
                  final detail = _AlertDetailPanel(
                    detail: _selectedAlert,
                    reviewNoteController: _reviewNoteController,
                    assigneeController: _assigneeController,
                    onReview: _loading ? null : _reviewAlert,
                  );
                  if (constraints.maxWidth < 900) {
                    return Column(
                      children: [feed, const SizedBox(height: 16), detail],
                    );
                  }
                  return Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: feed),
                      const SizedBox(width: 16),
                      Expanded(child: detail),
                    ],
                  );
                },
              ),
            ],
          ),
        ),
      ),
    );
  }

  List<String> get _outletIds {
    return {
      if (_selectedOutletId != null && _selectedOutletId!.isNotEmpty)
        _selectedOutletId!,
      ..._alerts.map((alert) => alert.outletId).where((id) => id.isNotEmpty),
    }.toList(growable: false)..sort();
  }

  Future<void> _refreshIfSignedIn() async {
    final token = await ref.read(tokenStoreProvider).readUserAccessToken();
    if (token != null && token.trim().isNotEmpty) {
      await _refresh();
    }
  }

  Future<void> _signIn() async {
    await _runAction(() async {
      final tokenPair = await ref
          .read(userAuthClientProvider)
          .login(
            email: _emailController.text.trim(),
            password: _passwordController.text,
          );
      await ref
          .read(tokenStoreProvider)
          .saveUserSession(
            accessToken: tokenPair.accessToken,
            refreshToken: tokenPair.refreshToken,
          );
      _message = 'Signed in.';
      await _loadOwnerData();
    });
  }

  Future<void> _refresh() async {
    await _runAction(_loadOwnerData);
  }

  Future<void> _loadOwnerData() async {
    final client = ref.read(ownerApiClientProvider);
    final date = _businessDate();
    final digest = await client.getDigest(
      date: date,
      outletId: _selectedOutletId,
    );
    final feed = await client.listAlerts(
      date: date,
      outletId: _selectedOutletId,
    );
    setState(() {
      _digest = digest;
      _alerts = feed.alerts;
      if (_selectedAlert != null &&
          !_alerts.any((alert) => alert.id == _selectedAlert!.summary.id)) {
        _selectedAlert = null;
      }
    });
  }

  Future<void> _openAlert(OwnerAlertSummary alert) async {
    await _runAction(() async {
      final detail = await ref.read(ownerApiClientProvider).getAlert(alert.id);
      setState(() {
        _selectedAlert = detail;
        _reviewNoteController.text = detail.summary.reviewNote ?? '';
      });
    });
  }

  Future<void> _reviewAlert(String decision) async {
    final alert = _selectedAlert;
    if (alert == null) {
      _setError('Select an alert first.');
      return;
    }
    await _runAction(() async {
      final result = await ref
          .read(ownerApiClientProvider)
          .reviewAlert(
            alertId: alert.summary.id,
            decision: decision,
            note: _reviewNoteController.text,
            assigneeStaffId: _assigneeController.text,
          );
      _message = result.taskId == null
          ? 'Alert marked ${result.alert.status}.'
          : 'Follow-up task ${result.taskId} created.';
      await _loadOwnerData();
      final refreshed = await ref
          .read(ownerApiClientProvider)
          .getAlert(alert.summary.id);
      setState(() => _selectedAlert = refreshed);
    });
  }

  Future<void> _runAction(Future<void> Function() action) async {
    setState(() {
      _loading = true;
      _error = null;
      _message = null;
    });
    try {
      await action();
    } on Object catch (error) {
      _setError(error.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) {
        setState(() => _loading = false);
      }
    }
  }

  void _setError(String message) {
    if (!mounted) {
      return;
    }
    setState(() {
      _error = message;
      _message = null;
    });
  }
}

class _OwnerSignInPanel extends StatelessWidget {
  const _OwnerSignInPanel({
    required this.emailController,
    required this.passwordController,
    required this.onSignIn,
  });

  final TextEditingController emailController;
  final TextEditingController passwordController;
  final VoidCallback? onSignIn;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Wrap(
          spacing: 12,
          runSpacing: 12,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            SizedBox(
              width: 260,
              child: TextField(
                controller: emailController,
                decoration: const InputDecoration(labelText: 'Owner email'),
                keyboardType: TextInputType.emailAddress,
              ),
            ),
            SizedBox(
              width: 180,
              child: TextField(
                controller: passwordController,
                decoration: const InputDecoration(labelText: 'Password'),
                obscureText: true,
              ),
            ),
            FilledButton.icon(
              onPressed: onSignIn,
              icon: const Icon(Icons.login),
              label: const Text('Sign in'),
            ),
          ],
        ),
      ),
    );
  }
}

class _OutletSwitcher extends StatelessWidget {
  const _OutletSwitcher({
    required this.selectedOutletId,
    required this.outletIds,
    required this.onChanged,
  });

  final String? selectedOutletId;
  final List<String> outletIds;
  final ValueChanged<String?> onChanged;

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        const Icon(Icons.storefront_outlined, size: 20),
        const SizedBox(width: 12),
        Expanded(
          child: DropdownButtonFormField<String>(
            initialValue: selectedOutletId ?? '',
            decoration: const InputDecoration(labelText: 'Outlet'),
            items: [
              const DropdownMenuItem<String>(
                value: '',
                child: Text('All outlets'),
              ),
              ...outletIds.map(
                (id) => DropdownMenuItem<String>(
                  value: id,
                  child: Text(id, overflow: TextOverflow.ellipsis),
                ),
              ),
            ],
            onChanged: (value) => onChanged(value == '' ? null : value),
          ),
        ),
      ],
    );
  }
}

class _DigestPanel extends StatelessWidget {
  const _DigestPanel({required this.digest});

  final OwnerDigest digest;

  @override
  Widget build(BuildContext context) {
    final paymentMix = digest.paymentMix.entries
        .map((entry) => '${entry.key}: ${_formatRupees(entry.value)}')
        .join('  ');

    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                const Icon(Icons.insights_outlined),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    '${digest.outletName} daily digest',
                    style: Theme.of(context).textTheme.titleLarge,
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 10,
              runSpacing: 10,
              children: [
                _MetricTile(
                  label: 'Sales',
                  value: _formatRupees(digest.netSales),
                ),
                _MetricTile(label: 'Bills', value: '${digest.billsCount}'),
                _MetricTile(
                  label: 'Discounts',
                  value: _formatRupees(digest.discountValue),
                ),
                _MetricTile(
                  label: 'Cancellations',
                  value: _formatRupees(digest.cancellationValue),
                ),
                _MetricTile(
                  label: 'Post-pay edits',
                  value: '${digest.postPaymentEdits}',
                ),
                _MetricTile(
                  label: 'At risk',
                  value: _formatRupees(digest.totalValueAtRisk),
                ),
              ],
            ),
            if (paymentMix.isNotEmpty) ...[
              const SizedBox(height: 12),
              Text(paymentMix, overflow: TextOverflow.ellipsis),
            ],
          ],
        ),
      ),
    );
  }
}

class _MetricTile extends StatelessWidget {
  const _MetricTile({required this.label, required this.value});

  final String label;
  final String value;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 132,
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: Theme.of(context).colorScheme.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(8),
        ),
        child: Padding(
          padding: const EdgeInsets.all(10),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(label, style: Theme.of(context).textTheme.labelMedium),
              const SizedBox(height: 4),
              Text(value, style: Theme.of(context).textTheme.titleMedium),
            ],
          ),
        ),
      ),
    );
  }
}

class _AlertFeed extends StatelessWidget {
  const _AlertFeed({
    required this.alerts,
    required this.selectedAlertId,
    required this.onOpen,
  });

  final List<OwnerAlertSummary> alerts;
  final String? selectedAlertId;
  final ValueChanged<OwnerAlertSummary>? onOpen;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'Ranked alerts',
              style: Theme.of(context).textTheme.titleLarge,
            ),
            const SizedBox(height: 8),
            if (alerts.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 20),
                child: Text('No alerts'),
              )
            else
              ...alerts.map(
                (alert) => Card(
                  elevation: 0,
                  color: alert.id == selectedAlertId
                      ? Theme.of(context).colorScheme.secondaryContainer
                      : Theme.of(context).colorScheme.surface,
                  shape: RoundedRectangleBorder(
                    side: BorderSide(color: Theme.of(context).dividerColor),
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: ListTile(
                    title: Text(alert.summaryText),
                    subtitle: Text(
                      '${alert.ruleKey} • ${alert.status} • ${alert.outletId}',
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: onOpen == null ? null : () => onOpen!.call(alert),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _AlertDetailPanel extends StatelessWidget {
  const _AlertDetailPanel({
    required this.detail,
    required this.reviewNoteController,
    required this.assigneeController,
    required this.onReview,
  });

  final OwnerAlertDetail? detail;
  final TextEditingController reviewNoteController;
  final TextEditingController assigneeController;
  final void Function(String decision)? onReview;

  @override
  Widget build(BuildContext context) {
    final detail = this.detail;
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: detail == null
            ? const Text('Select an alert')
            : Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    detail.summary.summaryText,
                    style: Theme.of(context).textTheme.titleLarge,
                  ),
                  const SizedBox(height: 8),
                  Text('Status: ${detail.summary.status}'),
                  const SizedBox(height: 12),
                  Text(
                    'Numbers',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 6),
                  _NumberRows(numbers: detail.summary.numbers),
                  const SizedBox(height: 12),
                  Text(
                    'Bill timeline',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 6),
                  if (detail.evidenceEvents.isEmpty)
                    const Text('No linked events')
                  else
                    ...detail.evidenceEvents.map(
                      (event) => ListTile(
                        contentPadding: EdgeInsets.zero,
                        dense: true,
                        leading: const Icon(Icons.receipt_long_outlined),
                        title: Text(event.type),
                        subtitle: Text(
                          'local ${event.localSeq} • server ${event.serverSeq}',
                        ),
                      ),
                    ),
                  const Divider(),
                  TextField(
                    controller: reviewNoteController,
                    decoration: const InputDecoration(labelText: 'Review note'),
                    maxLines: 2,
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: assigneeController,
                    decoration: const InputDecoration(
                      labelText: 'Follow-up assignee staff ID',
                    ),
                  ),
                  const SizedBox(height: 12),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      _ReviewButton(
                        label: 'Useful',
                        icon: Icons.thumb_up_alt_outlined,
                        onPressed: onReview == null
                            ? null
                            : () => onReview!.call('useful'),
                      ),
                      _ReviewButton(
                        label: 'False alarm',
                        icon: Icons.report_off_outlined,
                        onPressed: onReview == null
                            ? null
                            : () => onReview!.call('false_alarm'),
                      ),
                      _ReviewButton(
                        label: 'Resolved',
                        icon: Icons.check_circle_outline,
                        onPressed: onReview == null
                            ? null
                            : () => onReview!.call('resolved'),
                      ),
                      _ReviewButton(
                        label: 'Needs follow-up',
                        icon: Icons.assignment_outlined,
                        onPressed: onReview == null
                            ? null
                            : () => onReview!.call('needs_followup'),
                      ),
                    ],
                  ),
                ],
              ),
      ),
    );
  }
}

class _NumberRows extends StatelessWidget {
  const _NumberRows({required this.numbers});

  final AlertNumbers numbers;

  @override
  Widget build(BuildContext context) {
    final rows = <String>[
      ...numbers.counts.entries.map((entry) => '${entry.key}: ${entry.value}'),
      ...numbers.baseline.entries.map(
        (entry) => '${entry.key} baseline: ${entry.value}',
      ),
    ];

    if (rows.isEmpty) {
      return const Text('No numeric evidence');
    }

    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: rows
          .map(
            (row) =>
                Chip(visualDensity: VisualDensity.compact, label: Text(row)),
          )
          .toList(growable: false),
    );
  }
}

class _ReviewButton extends StatelessWidget {
  const _ReviewButton({
    required this.label,
    required this.icon,
    required this.onPressed,
  });

  final String label;
  final IconData icon;
  final VoidCallback? onPressed;

  @override
  Widget build(BuildContext context) {
    return OutlinedButton.icon(
      onPressed: onPressed,
      icon: Icon(icon),
      label: Text(label),
    );
  }
}

class _InfoBanner extends StatelessWidget {
  const _InfoBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.secondaryContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

class _ErrorBanner extends StatelessWidget {
  const _ErrorBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.errorContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

String _businessDate() {
  final now = DateTime.now();
  return '${now.year.toString().padLeft(4, '0')}-'
      '${now.month.toString().padLeft(2, '0')}-'
      '${now.day.toString().padLeft(2, '0')}';
}

String _formatRupees(int value) => 'Rs $value';
