import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../config/app_config.dart';
import '../manager/manager_tasks_screen.dart';
import '../owner/owner_cockpit_screen.dart';
import '../pos/staff_pos_screen.dart';

class HomeScreen extends ConsumerWidget {
  const HomeScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final config = ref.watch(appConfigProvider);

    return DefaultTabController(
      length: 3,
      child: Scaffold(
        appBar: AppBar(
          title: const Text('Novotron AI'),
          bottom: const TabBar(
            tabs: [
              Tab(icon: Icon(Icons.point_of_sale), text: 'Staff POS'),
              Tab(icon: Icon(Icons.insights_outlined), text: 'Owner'),
              Tab(icon: Icon(Icons.assignment_outlined), text: 'Manager'),
            ],
          ),
        ),
        body: Column(
          children: [
            Material(
              color: Theme.of(context).colorScheme.surfaceContainerHighest,
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 16,
                  vertical: 8,
                ),
                child: Row(
                  children: [
                    const Icon(Icons.cloud_outlined, size: 18),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        '${config.flavor.label} API: ${config.apiBaseUrl}',
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                  ],
                ),
              ),
            ),
            const Expanded(
              child: TabBarView(
                children: [
                  StaffPosScreen(),
                  OwnerCockpitScreen(),
                  ManagerTasksScreen(),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
